import { sameToken } from "./ask-ai-native-proposal.ts";
import { record, type NativeEvent } from "./ask-ai-native-turns.ts";

const maxFrame = 512 << 10;
const privateID = "ask-ai/";

// The sole terminal controls one thread. Its normal input and the panel's
// input share that TUI connection, which is subscribed even before a rollout
// exists. The relay never delivers native traffic to another client.
const queries = new Set([
  "initialize", "initialized", "account/read", "account/rateLimits/read", "config/read",
  "configRequirements/read", "model/list", "modelProvider/list", "thread/read", "thread/list",
  "thread/loaded/list", "thread/turns/list", "thread/items/list", "thread/name/set",
  "turn/interrupt", "thread/compact/start", "experimentalFeature/list", "app/list", "plugin/list",
  "mcpServerStatus/list", "skills/list",
]);

type Pending = { finish(row: NativeEvent): void; timeout: Timer };
type Peer = { upstream: WebSocket; queue: string[] };

export function codexRelay(options: {
  upstream: string;
  upstreamToken: string;
  terminalToken: string;
  cwd: string;
  observe(event: NativeEvent): void;
  onBound(id: string): void;
  onClosed(): void;
}) {
  let claimed = false;
  let thread = "";
  let startID: unknown;
  let upstream: WebSocket | undefined;
  const pending = new Map<string, Pending>();
  const listener = Bun.serve<Peer>({
    hostname: "127.0.0.1",
    port: 0,
    fetch(request, server) {
      if (!sameToken("Bearer " + options.terminalToken, request.headers.get("Authorization"))) {
        return new Response(null, { status: 401 });
      }
      if (new URL(request.url).pathname !== "/") return new Response(null, { status: 404 });
      if (claimed) return new Response(null, { status: 409 });
      const socket = new WebSocket(options.upstream, { headers: { Authorization: "Bearer " + options.upstreamToken } });
      if (!server.upgrade(request, { data: { upstream: socket, queue: [] } })) {
        socket.close();
        return new Response(null, { status: 400 });
      }
      claimed = true;
    },
    websocket: {
      maxPayloadLength: maxFrame,
      open(client) {
        const socket = upstream = client.data.upstream;
        socket.onopen = () => {
          for (const frame of client.data.queue.splice(0)) socket.send(frame);
        };
        socket.onmessage = event => {
          if (typeof event.data !== "string" || event.data.length > maxFrame) {
            client.close();
            return;
          }
          try {
            const row = record(JSON.parse(event.data));
            if (typeof row.id === "string" && row.id.startsWith(privateID) && !row.method) {
              const call = pending.get(row.id);
              if (call) {
                clearTimeout(call.timeout);
                pending.delete(row.id);
                call.finish(row);
              }
              return;
            }
            if (startID != null && row.id === startID && !row.method) {
              startID = undefined;
              const info = record(record(row.result).thread);
              if (typeof info.id !== "string" || info.cwd !== options.cwd) {
                client.close();
                return;
              }
              thread = info.id;
              options.onBound(thread);
            }
            if (typeof row.method === "string" && row.id !== undefined) {
              // Permission prompts have no panel recipient. Never grant one.
              if (row.method === "item/tool/requestUserInput") {
                socket.send(JSON.stringify({ id: row.id, result: { answers: {} } }));
              } else {
                socket.send(JSON.stringify({ id: row.id, error: { code: -32601, message: "This tool is unavailable in Ask AI." } }));
              }
              return;
            }
            if (row.id === undefined) options.observe(row);
            client.send(event.data);
          } catch {
            client.close();
          }
        };
        socket.onclose = () => client.close();
        socket.onerror = () => client.close();
      },
      message(client, data) {
        try {
          const row = record(JSON.parse(String(data)));
          const method = row.method;
          if (typeof row.id === "string" && row.id.startsWith(privateID)) {
            client.close();
            return;
          }
          const params = record(row.params);
          if (method === "thread/start" && !thread && startID == null && row.id != null) {
            // Strip all native settings overrides supplied by the terminal.
            startID = row.id;
            row.params = { cwd: options.cwd };
          } else if (method === "turn/start" || method === "turn/steer") {
            if (!thread || params.threadId !== thread || !textInput(params.input)) {
              refuse();
              return;
            }
            row.params = {
              threadId: thread, input: params.input,
              ...(method === "turn/steer" ? { expectedTurnId: params.expectedTurnId } : {}),
              // The user's terminal input cannot claim a panel's client ID.
            };
          } else if (typeof method !== "string" || !queries.has(method) ||
              (params.threadId && params.threadId !== thread)) {
            refuse();
            return;
          }
          const { upstream: socket, queue } = client.data;
          const frame = JSON.stringify(row);
          if (socket.readyState === WebSocket.OPEN) socket.send(frame);
          else if (queue.length < 32) queue.push(frame);
          else client.close();

          function refuse() {
            if (row.id !== undefined) client.send(JSON.stringify({
              id: row.id, error: { code: -32601, message: "That command is unavailable in Ask AI." },
            }));
          }
        } catch { client.close(); }
      },
      close(client) {
        client.data.upstream.close();
        for (const { timeout, finish } of pending.values()) {
          clearTimeout(timeout);
          finish({ error: true });
        }
        pending.clear();
        options.onClosed();
      },
    },
  });

  return {
    url: `ws://127.0.0.1:${listener.port}`,
    async call(method: "turn/start" | "turn/steer" | "thread/compact/start", params: NativeEvent) {
      const socket = upstream;
      if (!socket || socket.readyState !== WebSocket.OPEN || !thread || params.threadId !== thread) {
        throw new Error("The selected Codex terminal is unavailable.");
      }
      const id = privateID + crypto.randomUUID();
      return new Promise<NativeEvent>((resolve, reject) => {
        const timeout = setTimeout(() => {
          pending.delete(id);
          reject(new Error("The Codex terminal did not confirm the request."));
        }, 3000);
        pending.set(id, { timeout, finish: row => {
          if (row.error) reject(new Error("The Codex terminal declined the request."));
          else resolve(record(row.result));
        } });
        socket.send(JSON.stringify({ id, method, params }));
      });
    },
    stop() { listener.stop(true); },
  };
}

function textInput(input: unknown) {
  return Array.isArray(input) && input.length > 0 && input.every(row => {
    const item = record(row);
    return item.type === "text" && typeof item.text === "string";
  });
}
