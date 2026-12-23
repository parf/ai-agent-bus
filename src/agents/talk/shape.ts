// The points of Talk's answers that the agent relies on, stated once and run against the fake server in
// the tests and, by hand, against a real one in a conversation made for it. It writes a few messages as
// both accounts and leaves removing them to the caller, who gets their ids. The first account has to be a
// moderator there. The agent itself neither removes nor edits, so the caller brings both.
import { chatPath, capabilitiesPath, mePath, roomPath, talkCall, type Answer, type Login } from "./talkapi.ts";

export type Written = { by: Login; id: number };
export async function shapeFaults(a: Login, b: Login, token: string, written: Written[], remove: (w: Written) => Promise<unknown>, edit: (w: Written, message: string) => Promise<unknown>): Promise<string[]> {
  const faults: string[] = [];
  const check = (what: string, good: boolean) => { if (!good) faults.push(what); };
  const get = (path: string, params = {}, waitS = 0) => talkCall(a, { method: "GET", path, params, waitS });
  const ahead = (from: number, more = {}, waitS = 0) => get(chatPath(token), { lookIntoFuture: 1, lastKnownMessageId: from, timeout: waitS, includeLastKnown: 0, setReadMarker: 0, noStatusUpdate: 1, ...more }, waitS);
  const say = async (by: Login, message: string, more = {}): Promise<{ answer: Answer; row: any }> => {
    const answer = await talkCall(by, { method: "POST", path: chatPath(token), params: { message, ...more } });
    if (answer.status === 201) written.push({ by, id: answer.data.id });
    return { answer, row: answer.data };
  };

  const me = await get(mePath), id = me.data?.id;
  check("the account is named by its id", me.status === 200 && typeof id === "string" && id !== "");
  check("the capabilities name Talk's version", typeof (await get(capabilitiesPath)).data?.capabilities?.spreed?.version === "string");
  const list = await get(roomPath, { noStatusUpdate: 1 }), room = list.data?.find?.((r: any) => r.token === token);
  check("the list has the conversation, with its type, name and activity", list.status === 200 && Number.isInteger(room?.type) && typeof room?.displayName === "string" && Number.isInteger(room?.lastActivity));
  check("a conversation of this server names no other one", !room?.remoteServer);
  check("the list carries the server's time", /^\d{10}$/.test(list.stamp ?? ""));
  const quiet = await get(roomPath, { noStatusUpdate: 1, modifiedSince: Number(list.stamp) + 60 });
  check("a list with nothing new is 200, empty, with the time", quiet.status === 200 && Array.isArray(quiet.data) && quiet.data.length === 0 && quiet.stamp !== undefined);
  const people = await get(`${roomPath}/${token}/participants`);
  check("participants have a kind, id, name and role", people.data?.some?.((p: any) => p.actorType === "users" && p.actorId === id && typeof p.displayName === "string" && Number.isInteger(p.participantType)));

  const post = await say(a, "shape: a post of the agent"), own = post.row?.id;
  check("a post is 201 with the message", post.answer.status === 201 && Number.isSafeInteger(own));
  const recent = await get(chatPath(token), { lookIntoFuture: 0, limit: 3, setReadMarker: 0, noStatusUpdate: 1 });
  const ids = recent.data?.map?.((m: any) => m.id) ?? [];
  check("history is newest first and gives its oldest id", ids[0] === own && ids.every((x: number, i: number) => i === 0 || x < ids[i - 1]) && recent.given === String(ids.at(-1)));
  const idle = await ahead(own);
  check("nothing new is 304 without an id to go on from", idle.status === 304 && idle.given === undefined);
  check("the account sees its own post", recent.data?.[0]?.actorType === "users" && recent.data?.[0]?.actorId === id);
  // Ids are the server's, so a conversation has gaps where others wrote.
  const all_ids: number[] = [];
  for (let from = "0", more = true; more;) {
    const part = await get(chatPath(token), { lookIntoFuture: 0, limit: 200, lastKnownMessageId: from, setReadMarker: 0, noStatusUpdate: 1 });
    all_ids.push(...(part.data ?? []).map((m: any) => m.id));
    more = part.status === 200 && part.given !== undefined && part.given !== from; from = part.given ?? from;
  }
  const after_gap = all_ids.find((x, i) => i + 1 < all_ids.length && x - all_ids[i + 1]! > 1);
  const from_gap = after_gap === undefined ? undefined : await ahead(after_gap - 1, { limit: 1 });
  check("an id that is no message of the conversation still works as a position", after_gap !== undefined && from_gap?.data?.[0]?.id === after_gap);
  const started = Date.now(), held = await ahead(own, {}, 2);
  check("an idle poll is held", held.status === 304 && Date.now() - started >= 1500);

  const waiting = ahead(own, {}, 20), asked = Date.now();
  await Bun.sleep(300);
  const reply = await say(b, "shape: yes, go", { replyTo: own }), polled = await waiting;
  check("a held poll answers as soon as a message comes", polled.status === 200 && Date.now() - asked < 10_000);
  check("a reply names the message it answers", polled.data?.[0]?.id === reply.row?.id && polled.data?.[0]?.parent?.id === own);
  const mention = await say(b, `@${id} please {actor} go`), all = await say(b, "@all hello"), plain = await say(b, "one {file}\ntwo");
  const page = await ahead(reply.row?.id, { limit: 2 }), next = await ahead(Number(page.given), { limit: 2 });
  check("a poll is oldest first and gives its last id", page.data?.length === 2 && page.data[0].id === mention.row?.id && page.given === String(all.row?.id) && next.data?.[0]?.id === plain.row?.id);
  const asMe = Object.values(page.data?.[0]?.messageParameters ?? {}) as any[];
  check("a mention is a placeholder with the user's id", /^\{[\w-]+\} please \{actor\} go$/.test(page.data?.[0]?.message) && asMe.length === 1 && asMe[0].type === "user" && asMe[0].id === id);
  check("everybody is a placeholder of the kind call", (Object.values(page.data?.[1]?.messageParameters ?? {}) as any[])[0]?.type === "call");
  check("typed braces stay, and no parameters are an empty list", next.data?.[0]?.message === "one {file}\ntwo" && Array.isArray(next.data[0].messageParameters));
  check("an ordinary message is a comment without a system name", next.data?.[0]?.messageType === "comment" && next.data[0].systemMessage === "" && Number.isInteger(next.data[0].timestamp));

  const gone = await say(b, "shape: gone");
  await remove({ by: b, id: gone.row?.id });
  const after = await ahead(plain.row?.id), kinds = after.data?.map?.((m: any) => `${m.messageType}:${m.systemMessage}`) ?? [];
  check("a deleted message is another kind, and a system message says so", kinds[0] === "comment_deleted:" && kinds.includes("system:message_deleted"));
  const late = await say(a, "shape: too late", { replyTo: gone.row?.id });
  check("a reply to a deleted message is 400 reply-to", late.answer.status === 400 && late.answer.data?.error === "reply-to");
  const theirs = (await ahead(Number(plain.row?.id) - 1, { limit: 1 })).data?.[0];
  await edit({ by: a, id: plain.row?.id }, "shape: changed by a moderator");
  const changed = (await ahead(Number(plain.row?.id) - 1, { limit: 1 })).data?.[0];
  check("a message nobody edited names no editor", theirs?.id === plain.row?.id && !Object.keys(theirs).some(k => k.startsWith("lastEdit") && theirs[k]));
  check("a message changed by a moderator keeps its author and names the moderator", changed?.id === plain.row?.id && changed?.message === "shape: changed by a moderator" && changed?.actorId === plain.row?.actorId && changed?.lastEditActorType === "users" && changed?.lastEditActorId === id);
  const answer = await say(b, "shape: to the changed one", { replyTo: plain.row?.id }), carried = (await ahead(Number(answer.row?.id) - 1, { limit: 1 })).data?.[0]?.parent;
  check("a reply carries the message it answers as it is now, with who changed it", carried?.id === plain.row?.id && carried?.lastEditActorType === "users" && carried?.lastEditActorId === id);
  check("a text over the limit is 413", (await say(a, "x".repeat(32001))).answer.status === 413);
  check("an unknown conversation is 404", (await get(chatPath("zzzz0000zzzz"), { lookIntoFuture: 0 })).status === 404);
  return faults;
}
