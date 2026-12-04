export const askAIRuntimes = [
  { id: "claude", label: "Claude Code" },
  { id: "codex", label: "Codex" },
  { id: "opencode", label: "OpenCode" },
] as const;

export type AskAIRuntime = typeof askAIRuntimes[number]["id"];

export function isAskAIRuntime(value: unknown): value is AskAIRuntime {
  return askAIRuntimes.some(({ id }) => id === value);
}

export function decodeEnabledRuntimes(value: unknown): AskAIRuntime[] | undefined {
  if (!Array.isArray(value) || value.length > askAIRuntimes.length || !value.every(isAskAIRuntime) ||
      new Set(value).size !== value.length) return undefined;
  return value;
}
