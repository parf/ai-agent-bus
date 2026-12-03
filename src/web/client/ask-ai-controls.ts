// The session controls the panel offers in each state: a ready session takes
// a new conversation or compaction; a failed start takes only Reset, which is
// its recovery (the runner retires a session the failed start found running).
export function askAIControls(state: string | undefined): string[] {
  if (state === "ready") return ["reset", "compact"];
  if (state === "failed") return ["reset"];
  return [];
}
