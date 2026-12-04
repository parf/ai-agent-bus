// The session controls the panel offers in each state: a ready session takes
// compaction; a failed or stopped one takes only Start again (Reset), its
// recovery (the runner retires a session the failed start found running).
export function askAIControls(state: string | undefined): string[] {
  if (state === "ready") return ["compact"];
  if (state === "failed") return ["reset"];
  return [];
}

// A key in the question box sends it on Ctrl+Enter, or Cmd+Enter on macOS;
// plain Enter stays a newline, and Enter that ends an IME composition is not
// a send.
export function askAISendsOn(key: { key: string; ctrlKey: boolean; metaKey: boolean; isComposing?: boolean }, mac: boolean): boolean {
  if (key.key !== "Enter" || key.isComposing) return false;
  return key.ctrlKey || (mac && key.metaKey);
}

// The question box is always shown and takes text only while the session is ready.
export function askAITakesQuestions(state: string | undefined): boolean {
  return state === "ready";
}

export interface AskAILine { who: "You" | "Ask AI" | ""; text: string }

// The thread, oldest first: each question and what came of it. A line marks
// where a new session began, since the CLI remembers nothing of an ended one.
export function askAIThread(jobs: readonly { session: string; question: string; state: string; preview?: string; message?: string }[]): AskAILine[] {
  const lines: AskAILine[] = [];
  let session: string | undefined;
  for (const job of jobs) {
    if (session !== undefined && job.session !== session) lines.push({ who: "", text: "New session" });
    session = job.session;
    lines.push({ who: "You", text: job.question });
    const working = job.state === "accepted" || job.state === "progress";
    lines.push({ who: "Ask AI", text: [job.preview, working ? "Working…" : job.message].filter(Boolean).join("\n\n") });
  }
  return lines;
}
