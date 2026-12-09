// Pure shared dispatcher: safe to bundle in launchers without loading package metadata.
export const asks = ["help", "help-config", "help-secret", "help-json"] as const;
export type HelpAsk = typeof asks[number];

export function asksLine(extra: readonly string[]): string {
  return extra.length ? `Asks: ${extra.join(", ")}` : "";
}

const extraAsks = new Set<string>([...asks.slice(1), "image", "mcp", "status"]);

// Only a single declaration of known, distinct ask names grants discovery.
export function declaredAsks(help: string): string[] {
  const lines = help.split(/\r?\n/).filter(line => line.startsWith("Asks:"));
  if (lines.length !== 1) return [];
  const names = lines[0]!.slice(5).split(",").map(name => name.trim());
  return new Set(names).size === names.length && names.every(name => extraAsks.has(name)) ? names : [];
}
/** No ask alone permits normal work; every unknown ask is a normal reply. */
export function dispatchAsk(ask: string | undefined, extras: readonly string[] | undefined, help: (ask: HelpAsk) => string, handlers: Record<string, () => string> = {}): string | undefined {
  if (!ask) return undefined;
  if (ask !== "help" && !extras?.includes(ask)) return `unsupported: ${ask}`;
  if (Object.hasOwn(handlers, ask)) return handlers[ask]!();
  if ((asks as readonly string[]).includes(ask)) return help(ask as HelpAsk);
  if (ask === "mcp") return JSON.stringify({ tools: [] });
  return `unsupported: ${ask}`;
}
