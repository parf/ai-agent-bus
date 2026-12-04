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
