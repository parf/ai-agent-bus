// The points of Talk's answers that the agent relies on, stated once and run against the fake server in
// the tests and, by hand, against a real one in a conversation made for it. It writes a few messages as
// both accounts and leaves removing them to the caller, who gets their ids. The first account has to be a
// moderator there, and the second one is taken out of the conversation and put back. What the agent itself never
// does, the caller brings.
import { chatPath, capabilitiesPath, mePath, messagePath, reactionPath, roomPath, talkCall, type Answer, type Login } from "./talkapi.ts";

export type Written = { by: Login; id: number };
/** `w.by` takes a reaction to the message `w.id` back, and the first account changes who is there. */
export type Acts = { unreact: (w: Written, emoji: string) => Promise<unknown>; takeOut: (who: Login) => Promise<unknown>; putIn: (who: Login) => Promise<unknown> };
export async function shapeFaults(a: Login, b: Login, token: string, written: Written[], acts: Acts): Promise<string[]> {
  const faults: string[] = [];
  const check = (what: string, good: boolean) => { if (!good) faults.push(what); };
  const get = (path: string, params = {}, waitS = 0) => talkCall(a, { method: "GET", path, params, waitS });
  const ahead = (from: number, more = {}, waitS = 0) => get(chatPath(token), { lookIntoFuture: 1, lastKnownMessageId: from, timeout: waitS, includeLastKnown: 0, setReadMarker: 0, noStatusUpdate: 1, ...more }, waitS);
  const say = async (by: Login, message: string, more = {}): Promise<{ answer: Answer; row: any }> => {
    const answer = await talkCall(by, { method: "POST", path: chatPath(token), params: { message, ...more } });
    if (answer.status === 201) written.push({ by, id: answer.data.id });
    return { answer, row: answer.data };
  };
  // The agent's own: to one message each, as `w.by`.
  const edit = (w: Written, message: string) => talkCall(w.by, { method: "PUT", path: messagePath(token, String(w.id)), params: { message } });
  const remove = (w: Written) => talkCall(w.by, { method: "DELETE", path: messagePath(token, String(w.id)) });
  const react = (w: Written, reaction: string) => talkCall(w.by, { method: "POST", path: reactionPath(token, String(w.id)), params: { reaction } });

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

  // What is done besides writing: a row of its own each, about a message as it is now.
  const last = async (): Promise<number> => (await get(chatPath(token), { lookIntoFuture: 0, limit: 1, setReadMarker: 0, noStatusUpdate: 1 })).data?.[0]?.id;
  const done = async (act: () => Promise<unknown>): Promise<any[]> => { const from = await last(); await act(); return (await ahead(from)).data ?? []; };
  const about = (row: any, kind: string, who: Login, on: unknown): boolean => row?.messageType === "system" && row.systemMessage === kind && row.actorType === "users" && row.actorId === who.user && Number.isInteger(row.timestamp) && row.parent?.id === on;
  const said = await say(b, "shape: said"), theirs_now = said.row?.id, from_b = (row: any) => row?.parent?.actorType === "users" && row.parent.actorId === b.user;
  const [own_edit] = await done(() => edit({ by: b, id: theirs_now }, "shape: other words"));
  check("an edit has the words and names who changed them", about(own_edit, "message_edited", b, theirs_now) && from_b(own_edit) && own_edit.parent.message === "shape: other words" && own_edit.parent.lastEditActorType === "users" && own_edit.parent.lastEditActorId === b.user);
  const [others_edit] = await done(() => edit({ by: a, id: theirs_now }, "shape: a moderator's words"));
  check("a moderator's edit names both", about(others_edit, "message_edited", a, theirs_now) && from_b(others_edit) && others_edit.parent.lastEditActorId === id);
  const [removal] = await done(() => remove({ by: a, id: theirs_now })), before_it = (await ahead(own_edit?.id - 1, { limit: 1 })).data?.[0];
  check("a deletion names who did it and whose message it was", about(removal, "message_deleted", a, theirs_now) && from_b(removal) && removal.parent.deleted === true && removal.parent.messageType === "comment_deleted");
  check("an earlier edit shows then that the message is gone", about(before_it, "message_edited", b, theirs_now) && before_it.parent.deleted === true);
  const [reaction] = await done(() => react({ by: b, id: own }, "👍"));
  check("a reaction is the emoji, and a post of the account is its own", about(reaction, "reaction", b, own) && reaction.message === "👍" && reaction.parent.actorType === "users" && reaction.parent.actorId === id);
  const [back] = await done(() => acts.unreact({ by: b, id: own }, "👍"));
  check("a reaction taken back names the post", about(back, "reaction_revoked", b, own));
  const pair = await done(async () => { await react({ by: b, id: own }, "🎉"); await acts.unreact({ by: b, id: own }, "🎉"); });
  check("one taken back unread leaves both rows", pair.length === 2 && about(pair[0], "reaction_deleted", b, own) && about(pair[1], "reaction_revoked", b, own));
  const end = await last(), nothing = await ahead(end);
  await react({ by: b, id: own }, "👍");
  const around = await ahead(end - 1);
  check("asked for one message more, the server does not answer from memory", nothing.status === 304 && around.data?.length === 2 && around.data[0].id === end && about(around.data[1], "reaction", b, own));
  await acts.unreact({ by: b, id: own }, "👍");
  const person = (row: any, kind: string) => row?.systemMessage === kind && row.actorId === id && row.messageParameters?.user?.type === "user" && row.messageParameters.user.id === b.user;
  const [out] = await done(() => acts.takeOut(b)), [into] = await done(() => acts.putIn(b));
  check("people who are removed and added are named", person(out, "user_removed") && person(into, "user_added"));

  // What the three answer, and what the server refuses. It does not say why it takes no reaction.
  const mine = { by: a, id: (await say(a, "shape: to be changed")).row?.id }, asOther = { by: b, id: mine.id }, none = { by: a, id: 999_999_999 };
  const each = async (...calls: (() => Promise<Answer>)[]): Promise<string> => { const got: number[] = []; for (const call of calls) got.push((await call()).status); return got.join(" "); };
  const words = await edit(mine, "shape: changed"), row = words.data;
  check("an edit answers with its row, and the same words again are one more", words.status === 200 && about(row, "message_edited", a, mine.id) && row.parent.message === "shape: changed" && await each(() => edit(mine, "shape: changed")) === "200");
  check("an edit without words is 400, and a text over the limit 413", await each(() => edit(mine, " \n"), () => edit(mine, "x".repeat(32001))) === "400 413");
  check("a reaction is 201, the same again 200, and what is no emoji 400", await each(() => react(mine, "👍"), () => react(mine, "👍"), () => react(mine, "ok"), () => react(mine, ":+1:")) === "201 200 400 400");
  check("somebody who is no moderator may not change another's message", await each(() => edit(asOther, "x"), () => remove(asOther)) === "403 403");
  check("a message that is not there is 404", await each(() => edit(none, "x"), () => remove(none), () => react(none, "👍")) === "404 404 404");
  const taken = await remove(mine);
  check("a deletion answers with its row", taken.status === 200 && about(taken.data, "message_deleted", a, mine.id));
  check("a deleted message is 405, and 400 for a reaction", await each(() => remove(mine), () => edit(mine, "x"), () => react(mine, "👍")) === "405 405 400");
  const system = { by: a, id: taken.data?.id };
  check("and so is a system message", await each(() => remove(system), () => edit(system, "x"), () => react(system, "👍")) === "405 405 400");

  check("a text over the limit is 413", (await say(a, "x".repeat(32001))).answer.status === 413);
  check("an unknown conversation is 404", (await get(chatPath("zzzz0000zzzz"), { lookIntoFuture: 0 })).status === 404);
  return faults;
}
