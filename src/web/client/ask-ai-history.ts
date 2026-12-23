export const ASK_AI_HISTORY_PREFIX = "askai-history:";
const PREFIX = ASK_AI_HISTORY_PREFIX;
const MAX_EXCHANGES = 20;
const MAX_BYTES = 200_000;
const ID = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
const statuses = ["pending", "answer", "failed", "interrupted", "lost"] as const;

export type AskAIExchange = {
  id: string;
  question: string;
  answer: string;
  status: typeof statuses[number];
  time: number;
};

function decode(value: unknown): AskAIExchange[] {
  if (!Array.isArray(value)) return [];
  const rows = new Map<string, AskAIExchange>();
  for (const row of value) {
    if (!row || typeof row !== "object") continue;
    const { id, question, answer, status, time } = row;
    if (typeof id !== "string" || !ID.test(id) ||
        typeof question !== "string" || question.length > 4000 ||
        typeof answer !== "string" || answer.length > 16_000 ||
        !statuses.includes(status) || !Number.isSafeInteger(time) || time < 1) continue;
    rows.set(id, { id, question, answer, status, time });
  }
  return [...rows.values()].sort((a, b) => a.time - b.time);
}

export function purgeAskAIHistory(keep?: string) {
  try {
    for (let i = localStorage.length - 1; i >= 0; i--) {
      const key = localStorage.key(i);
      if (key?.startsWith(PREFIX) && (!keep || key !== keep && key !== `${keep}:posts`)) localStorage.removeItem(key);
    }
  } catch { /* Storage may be blocked. */ }
}

export function openAskAIHistory(principal: string) {
  const key = PREFIX + principal;
  let storage: Storage | undefined;
  try { storage = localStorage; } catch { /* Keep only the current tab's thread. */ }
  purgeAskAIHistory(key);
  let entries: AskAIExchange[] = [];

  function read() {
    if (!storage) return entries;
    let raw: string | null;
    try { raw = storage.getItem(key); }
    catch { storage = undefined; return entries; }
    if (!raw) return [];
    try { return decode(JSON.parse(raw)); }
    catch { return []; }
  }

  function change(edit: (rows: AskAIExchange[]) => AskAIExchange[]) {
    entries = edit(read()).slice(-MAX_EXCHANGES);
    const utf8 = new TextEncoder();
    let raw = JSON.stringify(entries);
    while (utf8.encode(raw).length > MAX_BYTES) {
      entries.shift();
      raw = JSON.stringify(entries);
    }
    try {
      if (entries.length) storage?.setItem(key, raw);
      else storage?.removeItem(key);
    } catch { storage = undefined; }
    return entries;
  }

  return { key, read, change };
}
