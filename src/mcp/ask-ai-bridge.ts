// The runtime's end of the runner's Ask AI bridge, for a runtime with no
// channel of its own: the runner's prompts become native turns, and the turn's
// whole answer goes back. The launcher's Codex and OpenCode starts
// serve it.
import { once } from "node:events";
import { createConnection, type Socket } from "node:net";
import { createInterface } from "node:readline";
import { boundedText, record, unknownDelivery, type NativeJob } from "./ask-ai-native-turns.ts";

export type Controls = {
  deliver(job: NativeJob, text: string): Promise<void>;
  compact(): Promise<void>;
  /** Interrupts the turn in flight; done once the runtime shows itself idle, and fails when it does not in time. */
  stop(waitMs: number): Promise<void>;
  /** The runtime's own session id, said with ready. */
  id?: string;
};

/** A refusal the panel shows as is, with the sign-in mark where a login is missing. */
export class Refusal extends Error {
  constructor(message: string, readonly login = "") {
    super(message);
  }
}

const stopped = "The question was stopped.";

/** How long a stop may take: inside the runner's own wait (internal/askai stopWait). */
export const ASK_AI_STOP_MS = 2_500;

export class AskAIBridge {
  ready = false;
  readonly stop = new AbortController();
  #socket: Socket;

  constructor(path: string) {
    this.#socket = createConnection(path);
    this.#socket.on("error", () => this.stop.abort());
    this.#socket.once("close", () => this.stop.abort());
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
      let pending: { id: string; delivered: Promise<void>; end(kind: "answer" | "failed", text: string): void } | undefined;
      for (;;) {
        const line = await lines.next();
        if (line.done) break;
        const packet = record(JSON.parse(line.value));
        const { id, kind, text } = packet;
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
        if (kind === "stop") {
          // Only the question it names is stopped. An interrupt that fails leaves the question in flight: the runner,
          // which gets no end for it, says that it could not be stopped.
          if (pending?.id === id) {
            const { delivered, end } = pending, until = Date.now() + ASK_AI_STOP_MS;
            const interrupt = async () => {
              // A runtime that has not taken the question yet would look idle, and start it after the stop.
              await delivered;
              // Too late, the person was told that it did not stop; ended, the interrupt would hit another turn.
              const left = until - Date.now();
              if (left <= 0 || pending?.id !== id) return;
              await controls.stop(left);
              end("failed", stopped);
            };
            void interrupt().catch(() => {});
          }
          continue;
        }
        if (kind !== "prompt" || typeof text !== "string") throw new Error("Invalid Ask AI request.");
        if (pending) {
          this.#emit({ kind: "failed", id, text: "The selected Ask AI session is still processing the previous question." });
          continue;
        }
        const end = (kind: "answer" | "failed", text: string) => {
          if (pending?.id !== id) return;
          pending = undefined;
          this.#emit({ kind, id, text: boundedText(text) });
        };
        const started = Promise.withResolvers<void>();
        pending = { id, end, delivered: started.promise };
        void controls.deliver({
          id,
          answer: text => end("answer", text),
          fail: text => end("failed", text),
        }, text).catch(() => end("failed", unknownDelivery)).finally(started.resolve);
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
