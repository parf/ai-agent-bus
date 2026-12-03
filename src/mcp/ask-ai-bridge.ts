// The runtime's end of the runner's Ask AI bridge, for a runtime with no
// channel of its own: the runner's prompts become native turns, and the turn's
// previews and answer go back. The confined native adapter and the launcher's
// Codex and OpenCode starts both serve it.
import { once } from "node:events";
import { createConnection, type Socket } from "node:net";
import { createInterface } from "node:readline";
import { boundedText, record, unknownDelivery, type NativeJob } from "./ask-ai-native-turns.ts";
import { ProposalForwarder } from "./ask-ai-propose.ts";

export type Controls = {
  deliver(job: NativeJob, text: string): Promise<void>;
  compact(): Promise<void>;
  /** The runtime's own session id, said with ready. */
  id?: string;
};

/** A refusal the panel shows as is, with the sign-in mark where a login is missing. */
export class Refusal extends Error {
  constructor(message: string, readonly login = "") {
    super(message);
  }
}

export class AskAIBridge {
  ready = false;
  readonly stop = new AbortController();
  readonly proposals: ProposalForwarder;
  #socket: Socket;

  constructor(path: string) {
    this.#socket = createConnection(path);
    this.#socket.on("error", () => this.stop.abort());
    this.#socket.once("close", () => this.stop.abort());
    this.proposals = new ProposalForwarder(packet => this.send(packet));
  }

  send(packet: object): Promise<void> {
    return new Promise((resolve, reject) => {
      this.#socket.write(JSON.stringify(packet) + "\n", err => err ? reject(err) : resolve());
    });
  }

  #emit(packet: object) { void this.send(packet).catch(() => this.stop.abort()); }

  /**
   * Opens the runtime, says ready, and serves the runner's requests until the
   * bridge or the runtime ends. A failure before ready is said as unavailable:
   * a Refusal's own text, otherwise `failure`.
   */
  async serve(open: () => Promise<Controls>, failure: string): Promise<void> {
    const input = createInterface({ input: this.#socket, crlfDelay: Infinity });
    const lines = input[Symbol.asyncIterator]();
    this.stop.signal.addEventListener("abort", () => input.close(), { once: true });
    try {
      if (this.#socket.connecting) await once(this.#socket, "connect");
      const controls = await open();
      this.stop.signal.throwIfAborted();
      await this.send(controls.id ? { kind: "ready", id: controls.id } : { kind: "ready" });
      this.ready = true;
      let pending: string | undefined;
      for (;;) {
        const line = await lines.next();
        if (line.done) break;
        const packet = record(JSON.parse(line.value));
        const { id, kind, text } = packet;
        if (kind === "proposal-result") {
          this.proposals.accept(id, text);
          continue;
        }
        if (typeof id !== "string" || !/^[A-Z2-7]{26}$/.test(id)) throw new Error("Invalid Ask AI request identifier.");
        if (kind === "compact") {
          const compact = async () => {
            let text: string | undefined;
            try { await controls.compact(); }
            catch { text = "The selected Ask AI session could not compact its current conversation."; }
            this.#emit({ kind: "compact-result", id, text });
          };
          void compact();
          continue;
        }
        if (kind !== "prompt" || typeof text !== "string") throw new Error("Invalid Ask AI request.");
        if (pending) {
          this.#emit({ kind: "failed", id, text: "The selected Ask AI session is still processing the previous question." });
          continue;
        }
        pending = id;
        let latest = "";
        let delivered = "";
        let timer: Timer | undefined;
        const end = (kind: "answer" | "failed", text: string) => {
          if (pending !== id) return;
          clearTimeout(timer);
          pending = undefined;
          this.#emit({ kind, id, text: boundedText(text) });
        };
        void controls.deliver({
          id,
          preview: value => {
            if (pending !== id || !value || value === latest) return;
            latest = value;
            if (!delivered) {
              delivered = latest;
              this.#emit({ kind: "progress", id, text: latest });
              return;
            }
            timer ??= setTimeout(() => {
              timer = undefined;
              if (pending === id && delivered !== latest) {
                delivered = latest;
                this.#emit({ kind: "progress", id, text: latest });
              }
            }, 120);
          },
          answer: text => end("answer", text),
          fail: text => end("failed", text),
        }, text).catch(() => end("failed", unknownDelivery));
      }
    } catch (err) {
      if (!this.ready && !this.#socket.destroyed) {
        const text = err instanceof Refusal ? err.message : failure;
        const login = err instanceof Refusal && err.login ? err.login : undefined;
        await this.send({ kind: "unavailable", text, login }).catch(() => {});
      }
    } finally {
      this.ready = false;
      this.stop.abort();
      this.#socket.end();
    }
  }
}
