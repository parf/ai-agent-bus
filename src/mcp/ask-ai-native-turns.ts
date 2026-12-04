export type NativeEvent = Record<string, unknown>;

export function record(value: unknown): NativeEvent {
  return value !== null && typeof value === "object" && !Array.isArray(value) ? value as NativeEvent : {};
}

export type NativeJob = {
  id: string;
  preview(text: string): void;
  answer(text: string): void;
  fail(message: string): void;
};

const limit = 16_000;
export const unknownDelivery = "Delivery could not be confirmed. Check the attached Ask AI session before resending.";

export function boundedText(text: string): string {
  const bytes = Buffer.from(text);
  if (bytes.length <= limit) return text;
  let end = limit;
  while ((bytes[end]! & 0xc0) === 0x80) end--;
  return bytes.subarray(0, end).toString();
}

class AnswerText {
  #parts = new Map<string, { text: string; complete: boolean }>();

  update(id: string, text: string, complete: boolean, append = false) {
    const old = this.#parts.get(id);
    if ((old?.complete && !complete) || (this.#parts.size >= 128 && !old)) return;
    this.#parts.set(id, { text: boundedText((append ? old?.text ?? "" : "") + text), complete });
  }

  has(id: string) { return this.#parts.has(id); }

  whole(complete = false) {
    return boundedText([...this.#parts.values()]
      .filter(part => !complete || part.complete).map(part => part.text).filter(Boolean).join("\n\n"));
  }
}

// The relay receives the same turn notifications as the selected terminal.
// Only a native user item carrying the runner's client id opens the output
// boundary. A second terminal input in that turn makes attribution ambiguous.
export class CodexTurns {
  active = "";
  #job?: { sink: NativeJob; turn: string; matching: boolean; text: AnswerText; final: string };
  #held?: NativeEvent[];

  constructor(public thread = "") {}

  begin(job: NativeJob, turn: string) {
    this.#job = { sink: job, turn, matching: false, text: new AnswerText(), final: "" };
  }

  confirm(id: string, turn: unknown) {
    const job = this.#job;
    if (!job || job.sink.id !== id) return;
    if (typeof turn !== "string" || !turn || (job.turn && job.turn !== turn)) {
      this.abort();
      return;
    }
    job.turn = turn;
  }

  abort() {
    const job = this.#job;
    this.#job = undefined;
    this.#held = undefined;
    job?.sink.fail(unknownDelivery);
  }

  // A connection that subscribed after the job's turn began (a thread the TUI
  // started cannot be subscribed before its first turn) missed that turn's
  // events: replay them from the thread's turns, by the same client id rule.
  // While the subscription is pending its events may arrive before its snapshot: hold them, apply the snapshot,
  // then replay them over it. Replay is idempotent by item and turn id.
  hold() {
    this.#held = [];
  }

  catchUp(turns: unknown) {
    const held = this.#held ?? [];
    this.#held = undefined;
    this.#snapshot(turns);
    // A turn the snapshot shows ended is settled: its held events would only bring it back as active.
    const ended = new Set((Array.isArray(turns) ? turns : []).map(record)
      .filter(turn => turn.status !== "inProgress" && typeof turn.id === "string").map(turn => turn.id));
    for (const event of held) {
      const params = record(event.params);
      if (!ended.has(params.turnId ?? record(params.turn).id)) this.observe(event);
    }
  }

  #snapshot(turns: unknown) {
    if (!Array.isArray(turns)) return;
    for (const value of turns) {
      const turn = record(value);
      if (turn.status === "inProgress" && typeof turn.id === "string") this.active = turn.id;
    }
    const job = this.#job;
    if (!job) return;
    for (const value of turns) {
      const turn = record(value);
      const items = Array.isArray(turn.items) ? turn.items.map(record) : [];
      const at = items.findIndex(item => item.type === "userMessage" && item.clientId === job.sink.id);
      if (at < 0 || typeof turn.id !== "string" || (job.turn && job.turn !== turn.id)) continue;
      const after = items.slice(at + 1);
      if (after.some(item => item.type === "userMessage")) {
        this.abort();
        return;
      }
      job.turn = turn.id;
      job.matching = true;
      for (const item of after) {
        if (item.type !== "agentMessage" || typeof item.id !== "string" || typeof item.text !== "string") continue;
        job.text.update(item.id, item.text, true);
        if (item.phase === "final_answer") job.final = boundedText(item.text);
      }
      if (job.text.whole()) job.sink.preview(job.text.whole());
      if (turn.status === "inProgress") return;
      const answer = job.final || job.text.whole(true);
      this.#job = undefined;
      if (turn.status === "completed" && answer.trim()) job.sink.answer(answer);
      else job.sink.fail(unknownDelivery);
      return;
    }
  }

  observe(event: NativeEvent) {
    if (this.#held) {
      this.#held.push(event);
      return;
    }
    const params = record(event.params);
    if (params.threadId !== this.thread || !this.thread) return;
    const turn = record(params.turn);
    if (event.method === "turn/started" && typeof turn.id === "string") this.active = turn.id;
    if (event.method === "turn/completed" && this.active === turn.id) this.active = "";
    const job = this.#job;
    const turnId = params.turnId ?? turn.id;
    if (!job || typeof turnId !== "string" || (job.turn && turnId !== job.turn)) return;
    const item = record(params.item);
    if (event.method === "item/started" && item.type === "userMessage") {
      if (item.clientId === job.sink.id) {
        job.turn = turnId;
        job.matching = true;
      } else if (job.matching) this.abort();
      return;
    }
    if (event.method === "turn/completed" && job.turn === turnId) {
      const answer = job.final || job.text.whole(true);
      this.#job = undefined;
      if (turn.status === "completed" && job.matching && answer.trim()) job.sink.answer(answer);
      else job.sink.fail(unknownDelivery);
      return;
    }
    if (!job.matching) return;
    if (event.method === "item/started" && item.type === "agentMessage" && typeof item.id === "string") {
      job.text.update(item.id, "", false);
    }
    if (event.method === "item/agentMessage/delta" && typeof params.itemId === "string" &&
        typeof params.delta === "string" && job.text.has(params.itemId)) {
      job.text.update(params.itemId, params.delta, false, true);
      job.sink.preview(job.text.whole());
    }
    if (event.method === "item/completed" && item.type === "agentMessage" && typeof item.id === "string" &&
        typeof item.text === "string" && job.text.has(item.id)) {
      job.text.update(item.id, item.text, true);
      if (item.phase === "final_answer") job.final = boundedText(item.text);
      job.sink.preview(job.text.whole());
    }
  }
}

// OpenCode exposes the inbox id as a durable event and delivers queued input
// only at a step boundary. Durable text endings can catch up after a lost SSE
// connection without reposting the input.
export class OpenCodeTurns {
  cursor = 0;
  #job?: { sink: NativeJob; inbox: string; started: boolean; finalStep: boolean; text: AnswerText };

  constructor(readonly session: string) {}

  begin(job: NativeJob) {
    this.#job = { sink: job, inbox: "", started: false, finalStep: false, text: new AnswerText() };
  }

  abort() {
    const job = this.#job;
    this.#job = undefined;
    job?.sink.fail(unknownDelivery);
  }

  recover(history: unknown) {
    const job = this.#job;
    if (!job) return;
    if (!Array.isArray(history)) {
      this.abort();
      return;
    }
    const rows = history.map(record);
    const input = rows.findIndex(row => row.type === "user" && record(row.metadata).message_id === job.sink.id &&
      record(row.metadata).source === "agent-bus");
    if (input < 0) {
      // The request may still be queued. Keep its inbox id and finish when the
      // subscribed native stream observes delivery or the runner times out.
      if (job.started) this.abort();
      return;
    }
    job.started = true;
    job.finalStep = false;
    job.text = new AnswerText();
    for (const row of rows.slice(0, input).reverse()) {
      if (row.type === "idle" || row.type === "user") {
        const answer = job.text.whole(true);
        this.#job = undefined;
        if ((row.type === "idle" ? row.outcome === "succeeded" : job.finalStep) && answer.trim()) job.sink.answer(answer);
        else job.sink.fail(unknownDelivery);
        return;
      }
      if (row.type !== "assistant" || typeof row.id !== "string" ||
          typeof record(row.time).completed !== "number" || !Array.isArray(row.content)) continue;
      for (const [ordinal, value] of row.content.entries()) {
        const part = record(value);
        if (part.type === "text" && typeof part.text === "string") job.text.update(row.id + ":" + ordinal, part.text, true);
      }
      job.finalStep = row.finish === "stop";
    }
    const preview = job.text.whole();
    if (preview) job.sink.preview(preview);
  }

  observe(event: NativeEvent) {
    const data = record(event.data);
    if (data.sessionID !== this.session) return;
    const sequence = record(event.durable).seq;
    if (typeof sequence === "number") {
      if (!Number.isSafeInteger(sequence) || sequence <= this.cursor) return;
      this.cursor = sequence;
    }
    const job = this.#job;
    if (!job) return;
    if (event.type === "session.inbox.enqueued" && typeof data.inboxID === "string") {
      const metadata = record(record(record(data.item).payload).metadata);
      if (metadata.message_id === job.sink.id && metadata.source === "agent-bus") {
        job.inbox = data.inboxID;
      }
    }
    if (event.type === "session.inbox.delivered" && typeof data.inboxID === "string") {
      if (job.inbox === data.inboxID) job.started = true;
      else if (job.started) {
        // A queued terminal message may start in the same execution after
        // our terminal step. It must not add its answer to this job.
        const answer = job.text.whole(true);
        this.#job = undefined;
        if (job.finalStep && answer.trim()) job.sink.answer(answer);
        else job.sink.fail(unknownDelivery);
      }
    }
    if (!job.started || this.#job !== job) return;
    if (event.type === "session.execution.failed" || event.type === "session.execution.interrupted") {
      this.abort();
      return;
    }
    if (event.type === "session.execution.succeeded") {
      const answer = job.text.whole(true);
      this.#job = undefined;
      if (answer.trim()) job.sink.answer(answer);
      else job.sink.fail(unknownDelivery);
      return;
    }
    if (event.type === "session.step.ended") job.finalStep = data.finish === "stop";
    if (typeof data.assistantMessageID !== "string" || !Number.isSafeInteger(data.ordinal)) return;
    const key = data.assistantMessageID + ":" + data.ordinal;
    switch (event.type) {
      case "session.text.started":
        job.text.update(key, "", false);
        break;
      case "session.text.delta":
        if (typeof data.delta !== "string" || !job.text.has(key)) return;
        job.text.update(key, data.delta, false, true);
        break;
      case "session.text.ended":
        if (typeof data.text !== "string") return;
        job.text.update(key, data.text, true);
        break;
      default:
        return;
    }
    job.sink.preview(job.text.whole());
  }
}
