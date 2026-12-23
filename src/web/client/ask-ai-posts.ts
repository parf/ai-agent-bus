import type { AskAIPost } from "../ask-ai.ts";
import { ASK_AI_HISTORY_PREFIX } from "./ask-ai-history.ts";

const MAX_POSTS = 10;

/** What a browser keeps of the session's own messages: those it shows, and the newest time it has taken in. */
export type AskAIPosts = { seen: number; rows: AskAIPost[] };

function decode(raw: string | null): AskAIPosts | undefined {
  if (!raw) return undefined;
  try {
    const { seen, rows } = JSON.parse(raw);
    if (!Number.isSafeInteger(seen) || seen < 0 || !Array.isArray(rows)) return undefined;
    return { seen, rows: rows.filter(row => row && typeof row.id === "string" && typeof row.text === "string" && Number.isSafeInteger(row.time)).slice(-MAX_POSTS) };
  } catch { return undefined; }
}

/**
 * Takes a history reply's posts in. Only posts newer than the last one seen are new, so a cleared one never comes back
 * and two pages of one browser show each once. A browser that has seen none starts with the running session's: the
 * posts of an earlier session belong to a thread it never had, or one that signing out deleted.
 */
export function mergeAskAIPosts(kept: AskAIPosts | undefined, posts: readonly AskAIPost[], session?: string): AskAIPosts {
  const fresh = posts.filter(post => kept ? post.time > kept.seen : post.session === session);
  const known = new Set(kept?.rows.map(row => row.id));
  return {
    seen: Math.max(kept?.seen ?? 0, ...posts.map(post => post.time)),
    rows: [...kept?.rows ?? [], ...fresh.filter(post => !known.has(post.id))].sort((a, b) => a.time - b.time).slice(-MAX_POSTS),
  };
}

export function openAskAIPosts(principal: string) {
  // Beside the thread and under its prefix, so everything that deletes the thread deletes the posts.
  const key = `${ASK_AI_HISTORY_PREFIX}${principal}:posts`;
  let kept: AskAIPosts | undefined;
  let storage: Storage | undefined;
  try { storage = localStorage; } catch { /* Keep only the current tab's posts. */ }

  function read(): AskAIPosts | undefined {
    try { if (storage) return kept = decode(storage.getItem(key)); }
    catch { storage = undefined; }
    return kept;
  }

  function write(next: AskAIPosts): AskAIPosts {
    kept = next;
    try { storage?.setItem(key, JSON.stringify(next)); } catch { storage = undefined; }
    return next;
  }

  return {
    key, read,
    take: (posts: readonly AskAIPost[], session?: string) => write(mergeAskAIPosts(read(), posts, session)),
    /** Clears what is shown and remembers how far it had come, up to a newer post the status named. */
    clear: (latest = 0) => write({ seen: Math.max(read()?.seen ?? 0, latest), rows: [] }),
  };
}
