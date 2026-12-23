// The client side of an Ask AI session's post socket: person mode's one tool
// that shows a message in the person's panel. The runner owns the socket and
// decides (internal/askai/posts.go); this only asks and passes its answer on.
import { createConnection } from "node:net";
import { ASK_AI_POST_TOOL } from "./ask-ai-instructions.ts";

const WAIT_MS = 10_000;
const MAX_BYTES = 16_000;

export const postTool = {
  name: ASK_AI_POST_TOOL,
  description: "Show a message in the person's Ask AI panel. Use it when they ask you to say, show, post or send something in Ask AI or in the panel, " +
    "for example from the terminal. It does not answer a panel question: that goes the usual way. Do not use it for an answer to a question you were asked to stop.",
  inputSchema: {
    type: "object",
    properties: { text: { type: "string", description: "the message to show, at most 16000 bytes" } },
    required: ["text"],
  },
};

const unreachable = "The message is not shown: this Ask AI session's connection to the panel is gone.";
// The runner may have stored it and its answer was lost, so neither "shown" nor "not shown" is true.
const unconfirmed = "The runner did not confirm the message. It may or may not be in the panel; ask the person before sending it again.";

/** Asks the runner to show text; the result says "shown" only when the runner stored it. */
export async function postToPanel(path: string, text: unknown, waitMs = WAIT_MS): Promise<{ text: string; isError?: true }> {
  const refused = (why: string) => ({ text: why, isError: true as const });
  if (typeof text !== "string" || !text.trim()) return refused("The message is empty.");
  if (Buffer.byteLength(text) > MAX_BYTES) return refused(`The message is longer than ${MAX_BYTES} bytes. Send a shorter one.`);
  if (!path.startsWith("/")) return refused(unreachable);
  return new Promise(resolve => {
    const socket = createConnection(path);
    let connected = false, answer = "";
    const end = (result: { text: string; isError?: true }) => { clearTimeout(timer); socket.destroy(); resolve(result); };
    const lost = () => end(refused(connected ? unconfirmed : unreachable));
    const timer = setTimeout(lost, waitMs);
    socket.setEncoding("utf8");
    socket.on("connect", () => { connected = true; socket.write(JSON.stringify({ text }) + "\n"); });
    socket.on("error", lost);
    socket.on("close", lost);
    socket.on("data", chunk => {
      answer += chunk;
      const line = answer.indexOf("\n");
      if (line < 0) { if (answer.length > 4096) lost(); return; }
      let reply: unknown;
      try { reply = JSON.parse(answer.slice(0, line)); } catch { return lost(); }
      const error = reply && typeof reply === "object" ? (reply as { error?: unknown }).error : "";
      if (error === undefined) end({ text: "The message is shown in the person's Ask AI panel." });
      else if (typeof error === "string" && error) end(refused(error));
      else lost();
    });
  });
}
