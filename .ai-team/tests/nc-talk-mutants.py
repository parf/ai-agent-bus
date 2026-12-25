#!/usr/bin/env python3
"""Break one rule of the Talk agent, or of the subscription rules it shares, at a time, and see the test named for it fail
on an assertion.

Take the lock `slow` on `smoke-gate` first (.claude/docs/testing.md#the-gate-lock); --check needs none. Then:
     python3 .ai-team/tests/nc-talk-mutants.py [id ...]   (every fault, or those named; about 80 s for all)
     python3 .ai-team/tests/nc-talk-mutants.py --check    (each fault still finds its place in the code, and its test)
The tests must first pass on the code as it is, else every fault would look caught. The daemon they need is
built for the run, and everything the run writes is in the checkout's tmp/ and removed after it.
"""
import concurrent.futures as cf
import os
from pathlib import Path
import re
import shutil
import signal
import subprocess
import sys
import tempfile
import time

TREE = Path(__file__).resolve().parents[2]
AGENTS = TREE / 'src/agents'
P, R, V, I, X = 'parse.test.ts', 'routing.test.ts', 'receive.test.ts', 'api.test.ts', 'agent.test.ts'
PORT, S = '../shared/subscription-port.ts', '../shared/subscriptions.test.ts'
FAULTS = []
GUARD = 'if (call.method !== "react" && !router.postedBy(e.from, token, call.id))'


def m(id, file, old, new, test, name):
    """In `file`, `new` in place of `old`: then the tests of `test` whose names match `name` must fail."""
    FAULTS.append((id, file, old, new, test, name))


# --- who wrote it, and what it says (message.ts)
m('id-any-kind-bare', 'message.ts', 'if (type === "users" && isUserId(text)) return text;', 'if (isUserId(text)) return text;', P, 'only a user of the server')
m('id-with-brackets', 'config.ts', '/^[^\\s/\\p{C}[\\]()"]+(?: +[^\\s/\\p{C}[\\]()"]+)*$/u', '/^[^\\s/\\p{C}](?:[^/\\p{C}]*[^\\s/\\p{C}])?$/u', P, 'only a user of the server')
m('id-user-unchecked', 'message.ts', 'if (type === "users" && isUserId(text)) return text;', 'if (type === "users") return text;', P, 'only a user of the server')
m('id-raw-kind', 'message.ts', 'const type = typeof kind === "string" && /^[a-z_]{1,30}$/.test(kind) ? kind : "unknown";', 'const type = String(kind);', P, 'only a user of the server')
m('own-by-id-only', 'message.ts', 'kind === "users" && who === me;', 'who === me;', P, 'only what a person wrote')
m('own-never', 'message.ts', 'own: isMe(m.actorType, m.actorId) || isMe(by.kind, by.id),', 'own: false,', V, 'the first start begins from now')
m('own-if-edited-lost', 'message.ts', 'own: isMe(m.actorType, m.actorId) || isMe(by.kind, by.id),', 'own: isMe(by.kind, by.id),', P, 'whoever edited a message last')
m('own-edit-answered', 'message.ts', 'own: isMe(m.actorType, m.actorId) || isMe(by.kind, by.id),', 'own: isMe(m.actorType, m.actorId),', P, 'whoever edited a message last')
m('edit-ignored', 'message.ts', 'const edited = (x: Raw): boolean => !!(x.lastEditActorType || x.lastEditActorId || x.lastEditTimestamp);', 'const edited = (_: Raw): boolean => false;', P, 'whoever edited a message last')
m('edit-ignored-whole', 'message.ts', 'const edited = (x: Raw): boolean => !!(x.lastEditActorType || x.lastEditActorId || x.lastEditTimestamp);', 'const edited = (_: Raw): boolean => false;', X, 'words that a moderator')
m('reply-changed-unseen', 'message.ts', '...(reply_to && edited(m.parent) && !isMe(m.parent.lastEditActorType, m.parent.lastEditActorId) ? { reply_changed: true as const } : {}), ', '', P, 'whoever edited a message last')
m('reply-own-edit-refused', 'message.ts', 'edited(m.parent) && !isMe(m.parent.lastEditActorType, m.parent.lastEditActorId)', 'edited(m.parent)', P, 'whoever edited a message last')
m('reply-changed-passed', 'routing.ts', 'if (replied && m.reply_changed && (listed || open)) {', 'if (false) {', R, 'that somebody else changed is not passed on')
m('reply-changed-passed-whole', 'routing.ts', 'if (replied && m.reply_changed && (listed || open)) {', 'if (false) {', X, 'words that a moderator')
m('reply-changed-any', 'routing.ts', 'if (replied && m.reply_changed && (listed || open)) {', 'if (m.reply_changed && (listed || open)) {', R, 'that somebody else changed is not passed on')
m('reply-changed-strangers-told', 'routing.ts', 'if (replied && m.reply_changed && (listed || open)) {', 'if (replied && m.reply_changed) {', R, 'that somebody else changed is not passed on')
m('reply-changed-listed-only', 'routing.ts', 'if (replied && m.reply_changed && (listed || open)) {', 'if (replied && m.reply_changed && listed) {', R, 'that somebody else changed is not passed on')
m('edit-needs-id', 'message.ts', 'const edited = (x: Raw): boolean => !!(x.lastEditActorType || x.lastEditActorId || x.lastEditTimestamp);', 'const edited = (x: Raw): boolean => !!x.lastEditActorId;', P, 'whoever edited a message last')
m('edit-needs-both', 'message.ts', 'const edited = (x: Raw): boolean => !!(x.lastEditActorType || x.lastEditActorId || x.lastEditTimestamp);', 'const edited = (x: Raw): boolean => !!(x.lastEditActorType || x.lastEditTimestamp);', P, 'whoever edited a message last')
m('fill-twice', 'message.ts', 'const text = fill(m.message, parameters, shown) + file;', 'const text = fill(fill(m.message, parameters, shown), parameters, shown) + file;', P, 'placeholders are filled once')
m('fill-inherited', 'message.ts', 'const p = own(parameters, key); return', 'const p = ({ ...parameters } as any)[key]; return', P, 'placeholders are filled once')
m('fill-name-raw', 'message.ts', 'const name = plainName(typeof parameter.name === "string" ? parameter.name : "") || "someone";', 'const name = String(parameter.name);', P, 'placeholders are filled once')
m('fill-name-unquoted', 'message.ts', 'return /^[\\p{L}\\p{M}\\p{Nd}]+$/u.test(name) ? `@${name}` : `@"${name}"`;', 'return `@${name}`;', P, 'placeholders are filled once')
m('fill-object-unquoted', 'message.ts', '${JSON.stringify(oneLine(parameter.name))}', '${oneLine(parameter.name)}', P, 'placeholders are filled once')
m('mention-other-server', 'message.ts', ' && !p.server;', ';', P, 'placeholders are filled once')
m('mention-any-type', 'message.ts', 'p.type === "user" && p.id === me', 'p.id === me', P, 'placeholders are filled once')
m('system-as-text', 'message.ts', ' || m.systemMessage !== ""', '', P, 'only what a person wrote')
m('deleted-as-text', 'message.ts', ' || !written.has(m.messageType)', '', P, 'only what a person wrote')
m('name-uncut', 'message.ts', 'return plain.length > nameLimit ? plain.slice(0, nameLimit - 1).join("").trimEnd() + "…" : plain.join("");', 'return name ?? "";', P, 'names and texts keep')
m('line-marks-kept', 'message.ts', '.replace(/[\\s\\p{C}\\p{Zl}\\p{Zp}]+/gu, " ")', '.replace(/\\n+/gu, " ")', P, 'names and texts keep')
m('indent-none', 'message.ts', '.replace(/\\r\\n?|[\\n\\v\\f\\u0085\\u2028\\u2029]/g, "\\n  ")', '', P, 'names and texts keep')
m('controls-kept', 'message.ts', '.replace(/[^\\n\\t\\P{Cc}]/gu, "")', '', P, 'names and texts keep')
# --- what reaches whom (routing.ts)
m('drop-ignored', 'routing.ts', 'if (chat?.handler === "drop") return;', '', R, 'a dropped conversation')
m('all-addressed', 'routing.ts', 'const addressed = room.type === 1 || m.mentioned || replied;', 'const addressed = true;', R, 'in a group only a mention')
m('reply-to-any', 'routing.ts', 'm.reply_to !== undefined && this.mapped(room.token, m.reply_to)', 'm.reply_to !== undefined', R, 'in a group only a mention')
m('all-listed', 'routing.ts', 'const listed = own(config.users, m.person) !== undefined;', 'const listed = true;', R, 'subscriptions get what is not')
m('open-everywhere', 'routing.ts', 'const open = chat?.anyone === true;', 'const open = true;', R, 'guests, bots and people')
m('bots-may-pick', 'routing.ts', 'if (m.kind === "bots" || (!open', 'if ((!open', R, 'guests, bots and people')
m('guests-are-answered', 'routing.ts', 'if (m.kind === "bots" || (!open && m.kind !== "users")) return;', 'if (m.kind === "bots") return;', R, 'guests, bots and people')
m('taken-and-routed', 'routing.ts', 'if (taken || !addressed) return;', 'if (!addressed) return;', R, 'where anyone may, a stranger')
m('stranger-reply-to-sub', 'routing.ts', 'const taken = !(addressed && open && replied) && await', 'const taken = await', R, 'where anyone may, a stranger')
m('stranger-lines-raw', 'routing.ts', 'text: listed ? m.plain : indented(m.plain)', 'text: m.plain', R, 'where anyone may, a stranger')
m('notice-name-raw', 'routing.ts', 'name "${plainName(r.message.name)}"', 'name "${r.message.name}"', R, 'a user who is not listed')
# --- positions and polls (receive.ts)
m('given-ignored', 'receive.ts', 'if (a.given !== undefined && past(a.given)) to(a.given);', '', V, 'server hides make a page short')
m('short-page-is-last', 'receive.ts', 'if (poll ? !this.wanted.has(token) : still)', 'if (poll ? !this.wanted.has(token) : (a.data ?? []).length < pageSize)', V, 'server hides make a page short')
m('locate-short-is-last', 'receive.ts', 'if (a.status === 304 || a.given === undefined', 'if (rows.length < pageSize || a.given === undefined', V, 'server hides make a page short')
m('locate-one-page', 'receive.ts', '      before = a.given;\n    }\n  }', '      return at(String(first - 1));\n    }\n  }', V, 'even when many came at once')
m('overlap-none', 'receive.ts', 'const overlapS = 30;', 'const overlapS = 0;', V, 'enters the list a little after')
m('mark-by-time-only', 'receive.ts', '(activity < stamp - overlapS ? `${activity}` : `${activity} at ${stamp}`)', '`${activity}`', V, 'hides its last message')
m('hidden-last-unseen', 'receive.ts', '(room.last === undefined || (idOrder(room.last, last) ?? 0) > 0)', '(idOrder(room.last ?? "0", last) ?? 0) > 0', V, 'hides its last message')
m('window-none', 'receive.ts', 'old = date < Number(this.stamp) - windowS;', 'old = false;', V, 'older than a day')
m('skip-uncounted', 'receive.ts', 'if (count.old > 0) this.deps.log(', 'if (count.old > 1e9) this.deps.log(', V, 'older than a day')
m('catch-up-forgets', 'receive.ts', 'old = date < Number(this.stamp) - windowS;', 'old = date < Number(this.stamp) - 60;', V, 'leads to the same after a stop')
m('position-first', 'receive.ts', '        if (room && m && !m.own) {', '        to(rows[i]!.id);\n        if (room && m && !m.own) {', V, 'a stop inside a batch')
m('uncertain-again', 'receive.ts', 'const uncertain = e instanceof SendUncertain;', 'const uncertain = false;', V, 'tried three times in place')
m('refused-again', 'receive.ts', 'if (refused || uncertain || attempt === 3)', 'if (uncertain || attempt === 3)', V, 'tried three times in place')
m('one-try', 'receive.ts', 'if (refused || uncertain || attempt === 3)', 'if (true)', V, 'tried three times in place')
m('other-account-kept', 'receive.ts', 'if (this.me && (this.me.server !== me.server || this.me.user !== me.user))', 'if (this.me && this.me.server !== me.server)', V, 'positions of another server')
m('other-server-kept', 'receive.ts', 'if (this.me && (this.me.server !== me.server || this.me.user !== me.user))', 'if (this.me && this.me.user !== me.user)', V, 'positions of another server')
m('silent-read', 'receive.ts', 'row.type !== 4 && row.type !== 6 && !row.remoteServer', '!row.remoteServer', V, 'the changelog and the note')
m('other-server-read', 'receive.ts', 'row.type !== 4 && row.type !== 6 && !row.remoteServer', 'row.type !== 4 && row.type !== 6', V, 'a conversation of another server')
m('no-cap', 'receive.ts', 'active.slice(0, cap)', 'active', V, 'the place of a poll goes')
m('oldest-first', 'receive.ts', '.sort((a, b) => b.activity - a.activity)', '.sort((a, b) => a.activity - b.activity)', V, 'never more polls than allowed')
m('read-marker', 'receive.ts', 'timeout: waitS, limit: pageSize, includeLastKnown: 0, setReadMarker: 0,', 'timeout: waitS, limit: pageSize, includeLastKnown: 0, setReadMarker: 1,', V, 'long-polled from the id')
m('other-account-old-page', 'receive.ts', 'if (this.spots.get(token) !== spot) return;', '', V, 'what a poll of the old account brings')
m('busy-loop', 'receive.ts', 'else if (still && Date.now() - asked < 1000) await this.rest(1000);', '', V, 'does not hold a poll')
m('limited-not-down', 'receive.ts', '[429, 502, 503, 504]', '[502, 503, 504]', V, 'a server that fails|a 429 rests')
m('limit-rest-ignored', 'receive.ts', 'await this.rest(Math.max(wait, (limited ?? 0) * 1000));', 'await this.rest(wait);', V, 'a 429 rests')
m('down-all-ask', 'receive.ts', 'if (this.down !== undefined) await this.isUp;\n', '', V, 'a 429 rests')
m('left-kept', 'receive.ts', 'if (whole) for (const token of this.spots.keys()) if (!this.rooms.has(token)) { this.spots.delete(token); this.dirty = true; }', '', V, 'the account left is forgotten')
m('first-start-replays', 'receive.ts', 'quiet && room.last !== undefined ? { last: room.last, since }', 'quiet ? { last: "0" }', V, 'the first start begins from now')
m('new-room-from-now', 'receive.ts', 'quiet = first || room.activity < before;', 'quiet = true;', V, 'a new conversation is heard from its first message, but')
m('use-unseen', 'receive.ts', 'refresh(): void { this.neededAt = 0; this.wakeUp(); }', 'refresh(): void { this.wakeUp(); }', V, 'comes into use')
m('use-at-next-look', 'receive.ts', 'refresh(): void { this.neededAt = 0; this.wakeUp(); }', 'refresh(): void { this.neededAt = 0; }', V, 'comes into use')
m('use-for-ever', 'routing.ts', 'post?.until > now', 'true', R, 'brings its conversation into use')
m('use-lost-at-start', 'routing.ts', 'try { stored.posts = JSON.parse(raw ?? "{}")?.messages ?? {}; } catch { /* the router says so */ }', '', R, 'brings its conversation into use')
m('use-not-updated', 'routing.ts', 'stored.posts = state.messages; ', '', R, 'brings its conversation into use')
# --- which positions are stored (receive.ts)
CAP, SAID = 'of too many positions', 'the warning about positions left out'
m('stored-all', 'receive.ts', 'return rows.slice(0, this.keepAtMost).map(', 'return rows.map(', V, CAP + '|the positions fit into one value')
m('stored-too-many', 'receive.ts', 'export const storedAtMost = 5_000;', 'export const storedAtMost = 10_000;', V, 'the positions fit into one value')
m('stored-unsorted', 'receive.ts', '}).sort((a, b) => b.rank - a.rank || b.activity - a.activity);', '});', V, CAP)
m('stored-oldest-first', 'receive.ts', 'b.rank - a.rank || b.activity - a.activity', 'b.rank - a.rank || a.activity - b.activity', V, CAP)
m('stored-by-time-only', 'receive.ts', 'b.rank - a.rank || b.activity - a.activity', 'b.activity - a.activity', V, CAP)
m('stored-unread-ignored', 'receive.ts', 'rank: !room || this.news(room) ? 2 :', 'rank: !room ? 2 :', V, CAP)
m('stored-use-ignored', 'receive.ts', ': this.needed.has(room.token) ? 1 : 0 }', ': 0 }', V, CAP)
m('stored-use-before-unread', 'receive.ts', 'rank: !room || this.news(room) ? 2 : this.needed.has(room.token) ? 1 : 0', 'rank: !room || this.needed.has(room.token) ? 2 : this.news(room) ? 1 : 0', V, CAP)
m('stored-before-use-is-known', 'receive.ts', """    await this.choose(); // before the save: which positions are stored depends on it
    if (this.dirty || Date.now() - this.savedAt >= this.timing.quietMs) this.save();
""", """    if (this.dirty || Date.now() - this.savedAt >= this.timing.quietMs) this.save();
    await this.choose();
""", V, CAP)
m('left-out-from-now', 'receive.ts', 'quiet = first || room.activity < before;', 'quiet = true;', V, CAP)
m('left-out-all-asked', 'receive.ts', 'quiet = first || room.activity < before;', 'quiet = first;', V, CAP)
m('left-out-from-this-list', 'receive.ts', 'const since = first ? Number(a.stamp) : before,', 'const since = Number(a.stamp),', V, CAP)
m('stored-warning-each-save', 'receive.ts', 'if (Date.now() - this.overStoredAt >= hourMs) {', 'if (true) {', V, SAID)
m('stored-warning-once-ever', 'receive.ts', 'this.overStoredAt = Date.now();', 'this.overStoredAt = Infinity;', V, SAID)
m('stored-warning-never', 'receive.ts', 'if (Date.now() - this.overStoredAt >= hourMs) {', 'if (false) {', V, SAID)
m('stored-warning-unread-unsaid', 'receive.ts', '${unread > 0 ? `; a restart now would skip unread messages in ${unread} of them` : ""}', '', V, CAP)
m('stored-warning-counts-read', 'receive.ts', '.filter(r => r.rank === 2).length', '.length', V, CAP)
# --- the login and the address (talkapi.ts, config.ts)
m('redirect-followed', 'talkapi.ts', 'redirect: "manual"', 'redirect: "follow"', I, 'a redirect is an answer')
m('write-again-5xx', 'talkapi.ts', '&& !first.maintenance && r.method === "GET"', '&& !first.maintenance', I, 'a read is asked again once')
m('read-not-again-5xx', 'talkapi.ts', 'pauseMs: 30_000, reread: true }', 'pauseMs: 30_000, reread: false }', I, 'a read is asked again once')
# --- a refused login is asked for twice, and then not until it changes (talkapi.ts, nc-talk.ts, receive.ts)
TWICE, ALONE, ENDS, SAYS = 'tried twice in a day', 'one request alone tries', 'a login that ends in use', 'a refusal says when'
m('login-every-minute', 'talkapi.ts', 'if (before && (before.last || Math.abs(Date.now() - before.at) < againMs)) throw before;', 'if (before && Math.abs(Date.now() - before.at) < againMs) throw before;', I, TWICE)
m('login-once', 'talkapi.ts', 'if (before && (before.last || Math.abs(Date.now() - before.at) < againMs)) throw before;', 'if (before) throw before;', I, TWICE)
m('login-no-minute', 'talkapi.ts', '(before.last || Math.abs(Date.now() - before.at) < againMs)', 'before.last', I, TWICE)
m('login-half-minute', 'talkapi.ts', 'againMs: 60_000,', 'againMs: 30_000,', I, TWICE)
m('login-first-is-last', 'talkapi.ts', 'this.refuse(login, before !== undefined)', 'this.refuse(login, true)', I, TWICE)
m('login-second-not-last', 'talkapi.ts', 'this.refuse(login, before !== undefined)', 'this.refuse(login, false)', I, TWICE)
m('login-each-tries', 'talkapi.ts', 'if (!trying) this.trying.set(', 'if (true) this.trying.set(', I, TWICE)
m('login-all-at-once', 'talkapi.ts', 'let trying = this.trying.get(login);', 'let trying: Promise<Answer> | undefined;', I, ALONE)
m('login-failing-server-asked', 'talkapi.ts', 'if (r.path === mePath || !signedIn(a)) return a;', 'if (r.path === mePath) return a;', I, ALONE)
m('login-asked-twice', 'talkapi.ts', 'if (r.path === mePath || !signedIn(a)) return a;', 'if (!signedIn(a)) return a;', I, ALONE)
m('login-any-answer-accepts', 'talkapi.ts', 'if (signedIn(a)) { this.accepted.add(login);', 'if (true) { this.accepted.add(login);', I, ALONE)
m('login-page-accepts', 'talkapi.ts', 'a.status === 200 && typeof a.data?.id === "string" && a.data.id !== ""', 'a.status === 200', I, ALONE)
m('login-never-accepted', 'talkapi.ts', 'this.accepted.add(login); ', '', I, ALONE)
m('login-others-may-have-arrived', 'talkapi.ts', 'throw e instanceof NoAnswer ? new NoAnswer(e.code, false) : e;', 'throw e;', I, ALONE)
m('login-try-not-stopped', 'talkapi.ts', 'Date.now() + 2 * answerMs + delayMs, this.stop,', 'Date.now() + 2 * answerMs + delayMs, undefined,', I, ALONE)
m('login-again-5xx', 'talkapi.ts', 'pauseMs: answerMs / 2, reread: false }', 'pauseMs: answerMs / 2, reread: true }', I, ALONE)
m('login-late-moves-minute', 'talkapi.ts', 'throw this.refused.get(login) ?? this.refuse(login, false);', 'throw this.refuse(login, false);', I, ENDS)
m('login-stays-accepted', 'talkapi.ts', '    this.accepted.delete(login);\n    throw', '    throw', I, ENDS)
m('login-ends-at-once', 'talkapi.ts', '?? this.refuse(login, false);', '?? this.refuse(login, true);', I, ENDS)
m('login-failure-counts', 'talkapi.ts', 'if (a.status === 401) throw this.refuse(', 'if (a.status === 401 || a.status === 429) throw this.refuse(', I, ENDS)
m('login-accepted-after-refusal', 'talkapi.ts', 'this.refused.delete(login); void this.stands(login);', 'void this.stands(login);', I, ENDS)
m('login-text-swapped', 'talkapi.ts', 'UTC; ${last\n', 'UTC; ${!last\n', I, SAYS)
m('login-text-now', 'talkapi.ts', '${new Date(at).toISOString()', '${new Date(0).toISOString()', I, SAYS)
m('login-new-each-call', 'nc-talk.ts', 'return known && sameLogin(known, now) ? known : (known = now);', 'return (known = now);', X, 'a changed login works')
m('login-old-for-ever', 'nc-talk.ts', 'return known && sameLogin(known, now) ? known : (known = now);', 'return (known ??= now);', X, 'a changed login works')
m('login-old-for-receiving', 'nc-talk.ts', 'if (session?.login === current) return session.me;', 'if (session) return session.me;', X, 'a changed login works')
# … over a restart as well: the refusal is stored, by the sum of the Secret and the server
STORED, NONE, LATEST, NEVER = 'a stored refusal holds', 'what is stored is no refusal', 'of the login tried last', 'a login that never worked is refused twice'
SAME = 'a.server === b.server && a.secret_sha === b.secret_sha'
m('secret-change-unseen', 'talkapi.ts', SAME, 'a.server === b.server', I, STORED)
m('server-change-unseen', 'talkapi.ts', SAME, 'a.secret_sha === b.secret_sha', I, STORED)
m('secret-change-unseen-whole', 'talkapi.ts', SAME, 'a.server === b.server', X, 'a changed login works')
m('server-change-unseen-whole', 'talkapi.ts', SAME, 'a.secret_sha === b.secret_sha', X, NEVER)
m('secret-by-its-login', 'nc-talk.ts', 'createHash("sha256").update(bytes)', 'createHash("sha256").update(`${user}:${password}`)', X, NEVER)
m('refusal-unheeded', 'talkapi.ts', 'this.refusal && sameLogin(this.refusal, login)', 'false', I, STORED)
m('refusal-of-any-login', 'talkapi.ts', 'this.refusal && sameLogin(this.refusal, login)', 'this.refusal', I, STORED)
m('refusal-second-is-first', 'talkapi.ts', 'new LoginRefused(this.refusal.at, this.refusal.last)', 'new LoginRefused(this.refusal.at, false)', I, STORED)
m('refusal-minute-anew', 'talkapi.ts', 'new LoginRefused(this.refusal.at, this.refusal.last)', 'new LoginRefused(Date.now(), this.refusal.last)', I, STORED)
m('refusal-waits-for-clock', 'talkapi.ts', 'Math.abs(Date.now() - before.at)', 'Date.now() - before.at', I, STORED)
m('refusal-untold', 'talkapi.ts', '    await this.store();\n', '', I, STORED)
m('refusal-outlives-login', 'talkapi.ts', 'this.refused.delete(login); void this.stands(login);', 'this.refused.delete(login);', I, STORED)
m('refusal-told-each-time', 'talkapi.ts', 'if (login !== this.tried || (!refused && !this.refusal)) return;', 'if (login !== this.tried) return;', I, STORED)
m('refusal-of-older-login', 'talkapi.ts', 'if (login !== this.tried || (!refused && !this.refusal)) return;', 'if (!refused && !this.refusal) return;', I, LATEST)
m('refusal-older-forgotten', 'talkapi.ts', 'this.refused.set(login, refused); void this.stands(login, refused);', 'void this.stands(login, refused);', I, LATEST)
m('refusal-read-blindly', 'talkapi.ts', '&& typeof x.last === "boolean"\n', '\n', I, NONE)
m('refusal-any-time', 'talkapi.ts', ' && !Number.isNaN(new Date(x.at).getTime())', '', I, NONE)
m('refusal-not-saved', 'nc-talk.ts', 'new Talk(stop.signal, () => receiver.save())', 'new Talk(stop.signal)', X, NEVER)
m('refusal-not-handed-over', 'nc-talk.ts', ' login: talk,', ' login: {},', X, NEVER)
AGAIN_UP, ALONE_THERE = 'a restart neither forgets a refused login', 'a login that never worked is stored without positions'
m('refusal-not-loaded', 'receive.ts', 'this.deps.login.refusal = readRefusal(s.refused);', '', V, AGAIN_UP)
m('refusal-not-stored', 'receive.ts', '...(refused ? { refused } : {}), ', '', V, AGAIN_UP)
m('alert-not-stored', 'receive.ts', ', ...(this.shown ? { alert: true } : {}) };', ' };', V, AGAIN_UP)
m('alert-stored-late', 'receive.ts', 'if (before !== !this.shown && !this.deps.signal.aborted) this.save();', '', V, AGAIN_UP)
m('alert-not-loaded', 'receive.ts', 'if (s.alert) this.refusal = this.shown = new LoginRefused(0, true);', '', V, AGAIN_UP)
m('alert-of-long-ago', 'receive.ts', 'if (s.alert) this.refusal = this.shown = new', 'if (s.alert) this.refusal = new', V, AGAIN_UP)
m('notice-too-early', 'receive.ts', 'if (s.alert) this.refusal = this.shown = new', 'if (s.alert) this.shown = new', V, AGAIN_UP)
m('no-positions-is-a-fault', 'receive.ts', 's.constructor === Object && Object.keys(s).every(', 'false && Object.keys(s).every(', V, ALONE_THERE)
m('no-positions-stored', 'receive.ts', 'this.me && this.stamp ? {', 'true ? {', V, ALONE_THERE)
m('first-failure-forgets', 'talkapi.ts', 'else if (before) void this.stands(login, before);', 'else void this.stands(login, before);', V, AGAIN_UP)
m('save-gives-up', 'receive.ts', 'if (this.deps.signal.aborted && attempt >= 3) break;', 'if (attempt >= 3) break;', V, 'a refusal is stored once the bus takes it')
# … and the second try counts as refused before it is sent, until the server says something else
SECOND, ENDED = 'a second try counts as the last one', 'an agent that ends during the second try'
LAST = 'if (before) try { await within(this.stands(login, { at: before.at, last: true }), answerMs / 2); } catch { throw before; }'
m('second-uncounted', 'talkapi.ts', LAST, '', V, ENDED)
m('second-uncounted-whole', 'talkapi.ts', LAST, '', X, NEVER)
m('second-sent-before-stored', 'talkapi.ts', LAST, 'if (before) void this.stands(login, { at: before.at, last: true });', I, SECOND)
m('second-store-unawaited', 'talkapi.ts', '    await this.store();\n', '    void this.store();\n', I, SECOND)
m('second-save-ends-at-once', 'receive.ts', 'return this.saving ??= (', 'this.saving ??= (', V, ENDED)
m('second-waits-without-end', 'talkapi.ts', 'await within(this.stands(login, { at: before.at, last: true }), answerMs / 2)', 'await this.stands(login, { at: before.at, last: true })', I, SECOND)
m('second-unstored-is-silence', 'talkapi.ts', 'catch { throw before; }', 'catch (e) { throw e; }', I, SECOND)
m('second-moves-the-time', 'talkapi.ts', '{ at: before.at, last: true }', '{ at: Date.now(), last: true }', I, SECOND)
m('second-failure-counts', 'talkapi.ts', '    else if (before) void this.stands(login, before);\n', '', I, SECOND)
m('second-silence-counts', 'talkapi.ts', 'if (before && !(e instanceof Stopped)) void this.stands(login, before);', '', I, SECOND)
m('second-stopped-uncounted', 'talkapi.ts', 'if (before && !(e instanceof Stopped)) void', 'if (before) void', V, ENDED)
# … and also when the server holds its answer back for longer than any other is waited for
HELD, UNHEARD, REVOKED, REAL, PAUSE = 'a refusal that comes later', 'a login that worked is asked about again', 'a login that is revoked on a server that answers late', 'the login has 40 seconds', 'a 429 to the login'
m('check-as-short', 'talkapi.ts', 'waitS: delayMs / 1000 }', 'waitS: 0 }', I, HELD)
m('check-cut-by-deadline', 'talkapi.ts', 'Date.now() + 2 * answerMs + delayMs', 'Date.now() + answerMs', I, HELD)
m('check-held-against-all', 'talkapi.ts', 'await within(trying, this.timing.answerMs)', 'await trying', I, HELD)
m('check-late-may-have-arrived', 'talkapi.ts', 'fail(new NoAnswer("", false))', 'fail(new NoAnswer("", true))', I, HELD)
m('check-real-delay', 'talkapi.ts', 'delayMs: 25_000 }', 'delayMs: 5_000 }', I, REAL)
m('check-for-every-request', 'talkapi.ts', '{ ...usual, answerMs: this.timing.answerMs }', '{ ...usual, answerMs: this.timing.answerMs + this.timing.delayMs }', I, REAL)
m('unheard-stays-accepted', 'talkapi.ts', 'if (e instanceof NoAnswer) this.accepted.delete(login);', '', I, UNHEARD)
m('unheard-stays-accepted-whole', 'talkapi.ts', 'if (e instanceof NoAnswer) this.accepted.delete(login);', '', V, REVOKED)
m('unheard-then-refused', 'talkapi.ts', 'throw this.refused.get(login) ?? this.refuse(login, false);', 'throw this.refused.get(login)!;', I, UNHEARD)
m('check-pause-hides-429', 'talkapi.ts', 'pauseMs: answerMs / 2', 'pauseMs: usual.pauseMs', I, PAUSE)
m('check-never-pauses', 'talkapi.ts', 'pauseMs: answerMs / 2', 'pauseMs: 0', I, PAUSE)
AWHILE = 'a server that is away for a while'
m('silence-is-a-refusal', 'talkapi.ts', 'throw e instanceof NoAnswer ? new NoAnswer(e.code, false) : e;', 'throw e instanceof NoAnswer ? this.refuse(login, before !== undefined) : e;', V, AWHILE)
m('failure-is-a-refusal', 'talkapi.ts', 'if (a.status === 401) throw this.refuse(', 'if (a.status === 401 || a.status >= 500) throw this.refuse(', V, AWHILE)
m('alert-to-nobody', 'receive.ts', 'JSON.stringify({ method: "write", log: name, level, text })', 'JSON.stringify({ method: "write", log: "#talk/other", level, text })', X, 'a changed login works')
RARE, AGAIN = 'a refused login is tried rarely', 'an alert that the bus did not take'
ORDER, PERHAPS, TOOK = 'the notice comes after the alert', 'the notice follows an alert that the bus perhaps took', 'the bus took an entry when'
m('refusal-rests-longest', 'receive.ts', 'if (e instanceof LoginRefused) { await this.rest(this.timing.tickMs); continue; }', 'if (e instanceof LoginRefused) { await this.rest(this.timing.quietMs); continue; }', V, RARE)
m('alert-at-first', 'receive.ts', 'if (e instanceof LoginRefused && e.last) this.refusal = e;', 'if (e instanceof LoginRefused) this.refusal = e;', V, RARE)
m('alert-each-look', 'receive.ts', 'if (this.telling || this.shown === now) return;', 'if (this.telling || !now) return;', V, RARE)
m('alert-never', 'receive.ts', 'if (e instanceof LoginRefused && e.last) this.refusal = e;', '', V, RARE + '|a login that ends while')
m('alert-end-unsaid', 'receive.ts', 'this.refusal = undefined; this.tellPage();', 'this.refusal = undefined;', V, RARE)
m('alert-end-unseen', 'receive.ts', 'this.refusal = undefined; this.tellPage();', 'this.tellPage();', V, RARE)
m('alert-end-each-look', 'receive.ts', 'if (taken) this.shown = now;', 'if (taken && now) this.shown = now;', V, RARE)
m('alerts-side-by-side', 'receive.ts', 'if (this.telling || this.shown === now) return;', 'if (this.shown === now) return;', V, ORDER)
m('alert-end-not-again', 'receive.ts', 'if (taken) this.shown = now;', 'if (taken || !now) this.shown = now;', V, ORDER)
m('alert-end-lost', 'receive.ts', ' else if (taken === undefined && now) this.shown = "unsure";', '', V, PERHAPS)
m('alert-end-of-none', 'receive.ts', 'else if (taken === undefined && now)', 'else if (now)', V, PERHAPS)
m('page-told-once', 'receive.ts', '.finally(() => { this.telling = false; })', '', V, RARE)
m('entry-refused-is-taken', 'receive.ts', '? !r.message.body.startsWith("error:") : undefined;', '? true : undefined;', V, TOOK)
m('entry-unanswered-is-refused', 'receive.ts', '? !r.message.body.startsWith("error:") : undefined;', '? !r.message.body.startsWith("error:") : false;', V, TOOK)
m('entry-without-bus-is-refused', 'receive.ts', '{ timeout: 10_000 }).catch(() => undefined);', '{ timeout: 10_000 }).catch(() => ({ kind: "answer", message: { body: "error:" } }) as any);', V, TOOK)
m('refused-asking-again', 'receive.ts', '${e instanceof LoginRefused ? "" : "; asking again"}', '; asking again', V, RARE)
m('alert-not-again', 'receive.ts', 'if (taken) this.shown = now;', 'if (taken || now) this.shown = now;', V, AGAIN)
m('alert-again-though-taken', 'receive.ts', 'if (taken) this.shown = now;', 'if (taken && !now) this.shown = now;', V, f'{RARE}|{AGAIN}')
m('alert-unconfirmed-is-refused', 'receive.ts', '${taken === false ? "take" : "confirm"}', 'take', V, PERHAPS)
m('alert-untaken-said-each-time', 'receive.ts', 'if (!taken && this.untold !== text)', 'if (!taken)', V, AGAIN)
m('alert-untaken-unsaid', 'receive.ts', 'if (!taken && this.untold !== text)', 'if (false)', V, AGAIN)
m('entry-untaken-said-once-ever', 'receive.ts', 'this.untold = taken ? undefined : text;', 'if (!taken) this.untold = text;', V, ORDER)
# --- what the server is told and what it is taken for (talkapi.ts)
OLD, NAMED = 'a list without the time it was made', 'every request names the agent'
m('no-time-taken', 'receive.ts', 'if (a.stamp === undefined) throw', 'if (false) throw', V, OLD)
m('no-time-unasked', 'receive.ts', 'await this.call({ method: "GET", path: capabilitiesPath })', 'await Promise.resolve({ status: 200 })', V, OLD)
m('version-unread-alone', 'receive.ts', '(e instanceof Down ? new Down(whyNoStamp(e.message), e.limitedS) : e)', 'e', V, OLD)
m('version-unread-hides-login', 'receive.ts', '(e instanceof Down ? new Down(', '(e instanceof Error ? new Down(', V, OLD)
m('version-unread-limit-lost', 'receive.ts', 'new Down(whyNoStamp(e.message), e.limitedS)', 'new Down(whyNoStamp(e.message))', V, 'a 429 rests')
m('version-refused-is-old', 'talkapi.ts', 'if (typeof a === "string" || a.status !== 200)', 'if (typeof a === "string")', V, OLD)
m('no-talk-is-old', 'receive.ts', 'if (a.status !== 200 || !Array.isArray(a.data)) throw new Down(whyNoList(a));', 'if (a.status !== 200) throw new Down(whyNoList(a));', V, OLD)
m('old-talk-unnamed', 'talkapi.ts', ': version > 0 ?', ': false ?', V, OLD)
m('old-talk-until-16', 'talkapi.ts', 'return version >= 16 ?', 'return version > 16 ?', V, OLD)
m('old-talk-before-15', 'talkapi.ts', 'return version >= 16 ?', 'return version >= 15 ?', V, OLD)
m('old-talk-any-number', 'talkapi.ts', '/^\\d{1,4}(?=\\.)/', '/\\d+/', V, OLD)
m('nameless', 'talkapi.ts', '"user-agent": userAgent, ', '', I, NAMED)
m('name-without-version', 'talkapi.ts', '`agent-bus-nc-talk/${VERSION}`', '"agent-bus-nc-talk"', I, NAMED)
# --- strangers and a changed post (routing.ts)
HOUR = 'strangers are told of a changed post once an hour'
m('changed-notice-each-time', 'routing.ts', 'if (Date.now() < (this.tellAgain.get(room.token) ?? 0)) return;', '', R, HOUR)
m('changed-notice-per-person', 'routing.ts', 'if (Date.now() < (this.tellAgain.get(room.token) ?? 0)) return;\n        this.tellAgain.set(room.token,', 'if (Date.now() < (this.tellAgain.get(m.person) ?? 0)) return;\n        this.tellAgain.set(m.person,', R, HOUR)
m('changed-notice-one-for-all', 'routing.ts', 'if (Date.now() < (this.tellAgain.get(room.token) ?? 0)) return;\n        this.tellAgain.set(room.token,', 'if (Date.now() < (this.tellAgain.get("") ?? 0)) return;\n        this.tellAgain.set("",', R, HOUR)
m('changed-notice-listed-too', 'routing.ts', '      if (!listed) {\n        // Once an hour', '      if (true) {\n        // Once an hour', R, HOUR)
m('changed-notice-once-ever', 'routing.ts', 'this.tellAgain.set(room.token, Date.now() + hourMs);', 'this.tellAgain.set(room.token, Infinity);', R, HOUR)
m('changed-notice-too-soon', 'routing.ts', 'const hourMs = 60 * 60_000;', 'const hourMs = 58 * 60_000;', R, HOUR)
m('reached-hidden', 'talkapi.ts', 'throw new NoAnswer(code, !neverSent.test(code));', 'throw new NoAnswer(code, false);', I, 'no answer is told apart')
m('error-names-address', 'talkapi.ts', 'throw new NoAnswer(code, !neverSent.test(code));', 'throw new NoAnswer(`${code} ${login.server}`, !neverSent.test(code));', I, 'no answer is told apart')
m('deadline-ignored', 'talkapi.ts', 'if (left <= 0) throw new DeadlinePassed();', '', I, 'no answer is told apart')
m('header-unchecked', 'talkapi.ts', '(v !== null && /^\\d{1,19}$/.test(v) ? v : undefined)', '(v ?? undefined)', I, 'has no data')
m('http-anywhere', 'config.ts', 'if (url.protocol !== "https:" && !(url.protocol === "http:" && here))', 'if (url.protocol !== "https:" && url.protocol !== "http:")', P, 'a safe way')
m('http-prefix-host', 'config.ts', '/^127\\.\\d+\\.\\d+\\.\\d+$/', '/^127\\.\\d+\\.\\d+\\.\\d+/', P, 'a safe way')
m('login-in-address', 'config.ts', 'if (url.username || url.password) return', 'if (false) return', P, 'a safe way')
m('users-any-kind', 'config.ts', '/^[^\\s/\\p{C}[\\]()"]+(?: +[^\\s/\\p{C}[\\]()"]+)*$/u', '/^[^\\s\\p{C}[\\]()"]+(?: +[^\\s\\p{C}[\\]()"]+)*$/u', P, 'only a user of the server|accepted whole')
m('token-any', 'config.ts', '(s.startsWith("#") && isToken(s.slice(1)) ? s.slice(1) : undefined)', '(s.startsWith("#") ? s.slice(1) : undefined)', P, 'a conversation is an alias')
# --- a conversation is written one way (config.ts, nc-talk.ts, routing.ts)
BARE, NAMES, ONEWAY = 'a conversation without # is refused', 'known by the names a person finds there', 'a conversation is written one way'
m('bare-unsaid', 'config.ts', '  if (bare.length > 0) return `write a conversation with #, as channels shows it: ${bare.join(", ")}`;\n', '', P, BARE)
m('bare-taken', 'config.ts', 'isToken(s.slice(1)) ? s.slice(1) : undefined)', 'isToken(s.slice(1)) ? s.slice(1) : isToken(s) ? s : undefined)', P, 'a conversation is an alias')
m('bare-alias-unsaid', 'config.ts', '.filter(([, value]) => bare(value))', '.filter(() => false)', P, BARE)
m('bare-chat-unsaid', 'config.ts', 'Object.keys(chats).filter(bare)', 'Object.keys(chats).filter(() => false)', P, BARE)
m('bare-default-unsaid', 'config.ts', '...(bare(usual) ?', '...(false ?', P, BARE)
m('bare-first-alone', 'config.ts', '${bare.join(", ")}', '${bare[0]}', P, BARE)
m('names-without-chats', 'config.ts', '...Object.keys(config.chats ?? {}).map(token => [token, `#${token}`] as const), ', '', P, NAMES)
m('names-without-default', 'config.ts', '...(usual.ok ? [[usual.token, usual.named] as const] : []),', '', P, NAMES)
m('names-without-aliases', 'config.ts', '    ...Object.entries(config.aliases).map(([alias, token]) => [token, `${alias} (#${token})`] as const),\n', '', P, NAMES)
m('absent-unsaid', 'nc-talk.ts', '  sayAbsent(config);\n', '', X, ONEWAY)
m('absent-each-look', 'nc-talk.ts', 'if (!absentThere.has(token)) ', '', X, ONEWAY)
m('absent-though-there', 'nc-talk.ts', '.filter(([token]) => !receiver.knows(token))', '', X, ONEWAY)
m('post-answers-bare', 'nc-talk.ts', 'token: `#${place.token}`, message_id', 'token: place.token, message_id', X, ONEWAY)
m('read-answers-bare', 'nc-talk.ts', 'token: `#${place.token}`, count', 'token: place.token, count', X, ONEWAY)
m('channels-answers-bare', 'nc-talk.ts', '({ token: `#${r.token}`, name', '({ token: r.token, name', X, ONEWAY)
m('forwarded-tag-bare', 'nc-talk.ts', '  tag: token => `#${token}`,\n', '', X, 'a subscription forwards matching')
m('forwarded-bare', 'nc-talk.ts', 'chat: `#${room.token}`, ...(room.title', 'chat: room.token, ...(room.title', X, 'a subscription forwards matching')
m('refused-bare', 'nc-talk.ts', '({ ...s, chat: `#${s.chat}` })', '({ ...s })', X, 'a stranger is told so')
m('notice-bare', 'routing.ts', 'conversation #${r.chat}, message', 'conversation ${r.chat}, message', R, 'a user who is not listed')
# --- the whole agent (nc-talk.ts)
m('refused-for-all', 'nc-talk.ts', 'if (!staff(e, name)) return fail("refused requires owner or maintainer");', '', X, 'a stranger is told so')
m('env-as-login', 'nc-talk.ts', 'const user = env.TALK_USER, password = env.TALK_APP_PASSWORD;', 'const user = env.TALK_USER ?? process.env.TALK_USER, password = env.TALK_APP_PASSWORD ?? process.env.TALK_APP_PASSWORD;', X, 'without its set-up')
m('lost-is-unsent', 'nc-talk.ts', 'e.reached ? "the message may have been posted, check with read" : "nothing was posted"', '"nothing was posted"', X, 'the methods read')
m('read-short-is-last', 'nc-talk.ts', 'if (a.given === undefined || a.given === before) break;', 'if (a.data.length < page || a.given === undefined) break;', X, 'the methods read')
m('name-as-alias', 'nc-talk.ts', '.join("")} ${JSON.stringify(r.name)} (', '.join("")} ${r.name} (', X, 'the methods read')
m('other-server-listed', 'nc-talk.ts', 'typeof r?.token === "string" && readable(r)', 'typeof r?.token === "string"', X, 'the methods read')
m('post-not-polled', 'nc-talk.ts', 'if (router.active().some(token => !receiver.expects(token))) receiver.refresh();', '', X, 'person.s Reply')
m('read-lines-raw', 'nc-talk.ts', '`${m.id} ${by(m)}: ${indented(m.text)}`', '`${m.id} ${by(m)}: ${m.text}`', X, 'the methods read')
m('sub-anywhere', 'nc-talk.ts', 'return rows.some(r => r.token === place.token) ? undefined : `the account is not in ${place.named}; add it to the conversation first`;', 'return undefined;', X, 'a subscription forwards')
m('read-anywhere', 'nc-talk.ts', 'why = await absent(who, place, deadline), found: TalkMessage[]', 'why = undefined, found: TalkMessage[]', X, 'the methods read')
m('post-anywhere', 'nc-talk.ts', 'if (why) return fail(why);\n  const tag =', 'const tag =', X, 'the methods read')
m('users-anywhere', 'nc-talk.ts', 'if (why) return fail(why);\n  const a = await talk.call(who, { method: "GET", path: `${roomPath}/${place.token}/participants`', 'const a = await talk.call(who, { method: "GET", path: `${roomPath}/${place.token}/participants`', X, 'the methods read')
m('turn-endless', 'receive.ts', 'if (!poll && pages === pagesAtOnce) return;', '', V, 'written to without end')
m('turn-unordered', 'receive.ts', '.sort((a, b) => (this.turn.get(a.token) ?? 0) - (this.turn.get(b.token) ?? 0))', '', V, 'written to without end')
m('unposted-if-parent-gone', 'nc-talk.ts', 'if ("error" in posted && posted.noReply) posted = await', 'if (false) posted = await', X, 'person.s Reply')
m('unconfigured-as-crash', 'nc-talk.ts', 'e instanceof NotReady && e.unconfigured ? 78 : 1', '1', X, 'without its set-up')
m('reply-not-waiting', 'nc-talk.ts', 'if (m.reply_to) await Promise.all(posting);', '', X, 'quicker than the server')
m('answers-not-waited-for', 'nc-talk.ts', 'onReply: message => recorded(router.answer(message))', 'onReply: message => router.answer(message)', X, 'quicker than the server')
# --- which kinds of events a subscription carries (../shared/subscription-port.ts)
TAKES, FORM, REFUSED, DAMAGED = 'takes the kinds it names', 'one choice of kinds', 'an unknown kind', 'stored kinds are damaged'
BY_NAME, LIST = 'offers no kinds refuses them by name', 'the list names the kinds'
m('tag-as-written-lost', PORT, 'this.options.tag?.(channel) ?? channel', 'channel', S, "a copy's tag")
m('tag-of-every-agent', PORT, 'this.options.tag?.(channel) ?? channel', '`#${channel}`', S, "a copy's tag")
m('kinds-unchecked', PORT, 'if (!(Array.isArray(selector.kinds) ? selector.kinds : ["messages"]).includes(event.kind)) return false;', '', S, TAKES)
m('kinds-none-is-all', PORT, 'selector.kinds : ["messages"]', 'selector.kinds : KINDS as readonly unknown[]', S, TAKES)
m('kinds-of-delivery-lost', PORT, 'kind: facts.kind ?? "messages"', 'kind: "messages"', S, TAKES)
m('kinds-of-message-unsaid', PORT, 'kind: facts.kind ?? "messages"', 'kind: facts.kind', S, TAKES)
m('kinds-messages-stored', PORT, 'only && String(only) !== "messages"', 'only', S, FORM)
m('kinds-as-typed', PORT, 'kinds && inOrder(kinds)', 'kinds', S, FORM)
m('kinds-repeated', PORT, '[...new Set(kinds)].sort(', '[...kinds].sort(', S, FORM)
m('kinds-unknown-left-out', PORT, '[...new Set(kinds)].sort(', '[...new Set(kinds)].filter(k => rank(k) >= 0).sort(', S, REFUSED)
m('kinds-empty-is-none', PORT, 'only && String(only)', 'only?.length && String(only)', S, REFUSED)
m('kinds-not-offered-taken', PORT, 'caps.kinds!.includes(k)', 'KINDS.includes(k)', S, REFUSED)
m('kinds-offered-by-all', PORT, 'this.validate = makeValidateSelector(options.selectors);', 'this.validate = makeValidateSelector({ ...options.selectors, kinds: KINDS });', S, DAMAGED)
m('kinds-as-filter', PORT, 'if (!this.options.selectors?.kinds && /^\\s*kinds=/i.test(filter)) throw noKinds();', '', S, BY_NAME)
m('kinds-word-anywhere', PORT, '/^\\s*kinds=/i.test(filter)', '/kinds=/i.test(filter)', S, BY_NAME)
m('kinds-after-a-space', PORT, '/^\\s*kinds=/i.test(filter)', '/^kinds=/i.test(filter)', S, BY_NAME)
m('kinds-in-small-letters', PORT, '/^\\s*kinds=/i.test(filter)', '/^\\s*kinds=/.test(filter)', S, BY_NAME)
m('kinds-refused-everywhere', PORT, 'if (!this.options.selectors?.kinds && /', 'if (/', S, 'left for it to judge')
m('kinds-no-code', PORT, 'const noKinds = () => new SubscriptionError("kinds= is not supported by this agent");', 'const noKinds = () => Error("kinds= is not supported by this agent");', S, BY_NAME)
m('kinds-code-of-the-list', PORT, 'const noKinds = () => new SubscriptionError("kinds= is not supported by this agent");', 'const noKinds = () => new SubscriptionError("invalid_filter", "kinds= is not supported by this agent");', S, BY_NAME)
m('kinds-key-unnamed', PORT, 'if (Object.hasOwn(selector, "kinds") && !caps.kinds) throw noKinds();', '', S, BY_NAME)
m('kinds-damaged-by-filter', PORT, 'rows.set(name, value);', 'rows.set(name, String(value.filter).startsWith("kinds=") ? "damaged" : value);', S, 'from before stays')
m('kinds-unlisted', PORT, '${named(r.selector, "kinds", "kinds")}', '', S, LIST)
m('kinds-listed-last', PORT, '${named(r.selector, "kinds", "kinds")} filter=${JSON.stringify(r.filter)}', ' filter=${JSON.stringify(r.filter)}${named(r.selector, "kinds", "kinds")}', S, LIST)
# --- the one key beside the rows that the loader passes over
SUBS, KNOWN, UNKNOWN = '../slack/subs.test.ts', 'unrelated current chat state', 'unsupported subscription formats'
NOTICES = 'if (kind === "json" && name === "notices") continue;'
m('notices-refused', PORT, NOTICES, '', SUBS, KNOWN)
m('notices-read-first', PORT, NOTICES, 'if (kind === "json" && name === "notices") { await kv.get("json", name, this.operation()); continue; }', SUBS, KNOWN)
m('notices-any-kind', PORT, NOTICES, 'if (name === "notices") continue;', SUBS, UNKNOWN)
m('notices-by-beginning', PORT, NOTICES, 'if (kind === "json" && String(name).startsWith("notices")) continue;', SUBS, UNKNOWN)
m('notices-by-end', PORT, NOTICES, 'if (kind === "json" && String(name).endsWith("notices")) continue;', SUBS, UNKNOWN)
m('notices-any-case', PORT, NOTICES, 'if (kind === "json" && String(name).toLowerCase() === "notices") continue;', SUBS, UNKNOWN)
m('notices-every-json', PORT, NOTICES, 'if (kind === "json" && !/^sub\\.[0-9a-f]{12}$/.test(String(name))) continue;', SUBS, UNKNOWN)
m('notices-ends-the-list', PORT, NOTICES, 'if (kind === "json" && name === "notices") break;', SUBS, UNKNOWN)

# --- what is done besides writing: the row and the line (events.ts)
E = 'events.ts'
LINE, WORDS, NO_EVENT = 'an event is one line', 'an edit has the words of whoever', 'are no events'
EMOJI, AWAY, FULL = 'a reaction is shown when it is one emoji', 'people of other servers', 'a line takes names until it is full'
m('event-own', E, ' || (row.actorType === "users" && row.actorId === me)) return undefined;', ') return undefined;', P, NO_EVENT)
m('event-own-by-id', E, '(row.actorType === "users" && row.actorId === me)', 'row.actorId === me', P, NO_EVENT)
m('event-reaction-to-others', E, 'if (on.actorType !== "users" || on.actorId !== me) return undefined;', '', P, NO_EVENT)
m('event-reaction-own-by-id', E, 'if (on.actorType !== "users" || on.actorId !== me) return undefined;', 'if (on.actorId !== me) return undefined;', P, NO_EVENT)
m('event-group-as-person', E, 'if (p.type !== "user") return undefined;', '', P, NO_EVENT)
m('event-anybodys-words', E, 'if (now?.person === person)', 'if (now)', P, WORDS)
m('event-deleted-as-changed', E, '(${on.deleted === true ? "deleted" : "changed again"} since)', '(changed again since)', P, WORDS)
m('event-text-forges-line', E, '`: ${indented(e.text)}`', '`: ${e.text}`', P, WORDS)
m('event-author-unsaid', E, 'author !== undefined && author !== person ?', 'false ?', P, LINE)
m('event-author-always', E, 'author !== undefined && author !== person ?', 'author !== undefined ?', P, LINE)
m('event-id-of-words', E, "/^[\\p{L}\\p{M}\\p{N}_.@+'%/-]+$/u.test(person) ? person : `\"${person}\"`", 'person', P, LINE)
m('event-self-added', E, 'who === person ? { deed: oneself }', 'false ? { deed: oneself }', P, LINE)
m('event-filter-sees-conversation', E, 'seen: e.text ?? words', 'seen: e.text ?? start + words', P, LINE)
m('event-filter-sees-no-text', E, 'seen: e.text ?? words', 'seen: words', P, LINE)
m('event-any-emoji', E, 'isEmoji(String(row.message)) ? row.message : "a reaction"', 'row.message', P, EMOJI)
m('event-emoji-and-words', E, "/^\\p{RGI_Emoji}$/v.test(s) ||", "/^\\p{RGI_Emoji}/v.test(s) ||", P, EMOJI)
m('event-emoji-many', E, "/^\\p{RGI_Emoji}$/v.test(s) ||", "/^\\p{RGI_Emoji}+$/v.test(s) ||", P, EMOJI)
m('event-emoji-without-mark', E, " || /^\\p{RGI_Emoji}$/v.test(`${s}\\ufe0f`)", '', P, EMOJI)
m('event-server-unsaid', E, 'typeof p.server === "string" && p.server !== "" ? personId("federated_users", `${p.id}@${p.server.replace(/^https:\\/\\//, "")}`) : personId("users", p.id)', 'personId("users", p.id)', P, AWAY)
m('event-server-scheme-cut', E, 'p.server.replace(/^https:', 'p.server.replace(/^https?:', P, AWAY)
m('event-deleted-person-lost', E, 'if (p.type === "highlight") return personId("deleted_users", "deleted_users");', '', P, AWAY)
m('event-line-over', E, 'Buffer.byteLength(start + more) > longestLine', 'Buffer.byteLength(start + words) >= longestLine', P, FULL)
m('event-line-start-uncounted', E, 'Buffer.byteLength(start + more)', 'Buffer.byteLength(more)', P, FULL)
m('event-line-by-letters', E, 'Buffer.byteLength(start + more)', '(start + more).length', P, FULL)
m('event-line-without-name', E, 'if (names > 0 && Buffer', 'if (Buffer', P, FULL)
m('event-line-given-again', E, '  do {\n    const { line', '  e = { ...e, people: e.people && [...e.people] };\n  do {\n    const { line', P, FULL)
m('event-line-lost', E, 'await give(line, seen);\n    e.people?.splice(0, names);', 'e.people?.splice(0, names);\n    await give(line, seen);', P, FULL)

# --- the kinds a subscription names (parse.ts)
NAMED = 'a subscription names its kinds'
m('kinds-typed-unknown', 'parse.ts', 'const odd = names.length === 0 ? "" : names.find(name => !(KINDS as readonly unknown[]).includes(name));', 'const odd = undefined as unknown;', P, NAMED)
m('kinds-typed-empty-list', 'parse.ts', 'names.length === 0 ? "" : names.find', 'names.find', P, NAMED)
m('kinds-typed-unread', 'parse.ts', 'word(4)?.startsWith("kinds=") ?', 'false ?', P, NAMED)
m('kinds-typed-twice', 'parse.ts', 'if (near === "kinds") return help("kinds= is there twice; write one, such as kinds=edits,reactions");', '', P, NAMED)
m('kinds-typed-near', 'parse.ts', 'if (near !== undefined) return help(`did you mean kinds= instead of ${near}=? It takes ${oneOrMore}`);', '', P, NAMED)
m('kinds-typed-in-small-letters', 'parse.ts', '/^(kinds?)=/i', '/^(kinds?)=/', P, NAMED)
m('kinds-json-in-filter', 'parse.ts', 'if (m === "sub.add" && /^\\s*kinds?=/i.test(filter ?? ""))', 'if (false)', P, NAMED)
m('kinds-json-every-filter', 'parse.ts', 'if (m === "sub.add" && /^\\s*kinds?=/i.test(filter ?? ""))', 'if (/^\\s*kinds?=/i.test(filter ?? ""))', P, NAMED)
m('kinds-json-lost', 'parse.ts', 'some({ method: m, channel, target, kinds, filter })', 'some({ method: m, channel, target, filter })', P, NAMED)
m('kinds-hide-selector', 'parse.ts', '/^(from|mentions|thread-reply)=/.exec(next)', '/^(from|mentions|thread-reply)=/.exec(word(4) ?? "")', P, 'the text form')

# --- what is done besides writing: when it is handed out (receive.ts)
BESIDES, LATE, BACK = 'what is done besides writing', 'a reaction that the server gives late', 'taken back before it was read'
GROUP, AFTER, NOW = 'added or removed in one go', 'after a stop events go on', 'receiving that starts from now'
HALF = 'leaves out the second row'
TELL = 'await this.attempt(`event ${e.id}`, token, () => this.deps.happened(e, room));'
m('event-kept', 'receive.ts', TELL, '', V, f'{BESIDES}|{LATE}')
m('event-one-try', 'receive.ts', TELL, 'await this.deps.happened(e, room).catch(() => {});', V, 'tried three times in place')
m('event-old-told', 'receive.ts', '&& !old && date >= (spot.since ?? 0)', '&& date >= (spot.since ?? 0)', V, AFTER)
m('event-old-counted', 'receive.ts', 'if (date >= (spot.since ?? Infinity)) delete spot.since;', 'if (date >= (spot.since ?? Infinity)) delete spot.since;\n        if (e && old) count.old++;', V, AFTER)
m('event-undone-told', 'receive.ts', '!this.undone(spot, e) &&', '!e.unread &&', V, BACK)
m('event-undone-by-person', E, 'const undone = `${person} ${post}`;', 'const undone = person;', V, BACK)
m('event-undone-by-post', E, 'const undone = `${person} ${post}`;', 'const undone = post;', V, BACK)
m('event-undone-in-one-page', 'receive.ts', 'if (this.spots.get(token) !== spot) return;\n', 'if (this.spots.get(token) !== spot) return;\n    this.unread.delete(spot);\n', V, BACK)
m('event-undone-for-ever', 'receive.ts', 'else if (at >= 0) unread.splice(at, 1);', 'else if (at >= 0) {}', V, BACK)
m('event-undone-left-over', 'receive.ts', 'if (a.status === 304) this.unread.delete(spot);', '', V, HALF)
m('event-undone-without-end', 'receive.ts', 'unread.slice(-undoneAtMost)', 'unread', V, HALF)
m('event-undone-one-alone', 'receive.ts', 'undoneAtMost = 100;', 'undoneAtMost = 1;', V, HALF)
m('event-undone-newest-forgotten', 'receive.ts', 'unread.slice(-undoneAtMost)', 'unread.slice(0, undoneAtMost)', V, HALF)
m('event-undone-too-old', 'receive.ts', '!this.undone(spot, e) && !old', '!old && !this.undone(spot, e)', V, AFTER)
m('event-people-apart', 'receive.ts', 'for (let next = rows[i + 1]?.e; goesOn(e, next); next = rows[++i + 1]?.e) e.people!.push(...next.people);', '', V, GROUP)
m('event-people-repeated', 'receive.ts', 'for (let next = rows[i + 1]?.e; goesOn(e, next); next = rows[++i + 1]?.e)', 'for (let j = i, next = rows[j + 1]?.e; goesOn(e, next); next = rows[++j + 1]?.e)', V, GROUP)
m('event-people-any-deed', E, ' && next.deed === e.deed', '', V, GROUP)
m('event-people-by-anybody', E, ' && next.person === e.person', '', V, GROUP)
m('event-before-told', 'receive.ts', ' && date >= (spot.since ?? 0)', '', V, NOW)
m('event-before-unmarked', 'receive.ts', '{ last: room.last, since }', '{ last: room.last }', V, NOW)
m('event-before-for-ever', 'receive.ts', 'if (date >= (spot.since ?? Infinity)) delete spot.since;', '', V, NOW)

# --- a conversation is read to its end before a subscription with kinds is stored (receive.ts)
END, JUST, STORING = 'everything that was there is handed out', 'a reaction of just now', 'while the subscription is being stored'
BOTH, LISTED, NOTHING, STOPPED = 'both bring goes out once', 'has not shown yet', 'nothing is stored, the reason', 'a stop while it reads'
LEFT = 'was removed from while it was read'
READ = 'await this.take(token, spot, await this.page(token, before, 0, until), count);'
m('end-unread', 'receive.ts', READ, '', V, f'{END}|{JUST}')
m('end-unhandled', 'receive.ts', READ, 'spot.last = (await this.page(token, before, 0, until)).given ?? from;', V, END)
m('end-one-page', 'receive.ts', 'if (spot.last === from && this.spots.get(token) === spot) break;', 'break;', V, END)
m('end-from-itself', 'receive.ts', 'String(BigInt(from) - (from === "0" ? 0n : 1n))', 'from', V, JUST)
m('end-before-the-first', 'receive.ts', '(from === "0" ? 0n : 1n)', '1n', V, JUST)
m('end-out-of-turn', 'receive.ts', 'this.inTurn(token, async () => {\n      const count', 'this.inTurn("", async () => {\n      const count', V, STORING)
m('row-taken-twice', 'receive.ts', 'Number.isSafeInteger(raw?.id) && past(raw.id)', 'Number.isSafeInteger(raw?.id)', V, BOTH)
m('end-old-look', 'receive.ts', 'this.up(); this.looked(asked);', 'this.up(); this.looked(); this.looked(asked);', V, LISTED)
m('end-part-of-the-list', 'receive.ts', 'await this.tick(asked.length > 0);', 'await this.tick(false);', V, LISTED)
m('end-at-next-look', 'receive.ts', 'this.asking.push(done); this.wakeUp();', 'this.asking.push(done);', V, LISTED)
m('end-look-after-the-stop', 'receive.ts', 'if (!this.deps.signal.aborted) await new Promise<void>(done', 'await new Promise<void>(done', V, STOPPED)
m('end-failed-look-unsaid', 'receive.ts', 'this.close(e); this.looked();', 'this.close(e);', V, LISTED)
m('end-of-unknown', 'receive.ts', 'return this.rooms.has(token) ? this.spots.get(token) : undefined;', 'return this.spots.get(token);', V, LISTED)
m('end-asks-failing-server', 'receive.ts', 'if (this.down !== undefined) throw new Down(this.down); // only the list loop asks a failing server again', '', V, NOTHING)
m('end-stored-all-the-same', 'receive.ts', READ, 'await this.page(token, before, 0, until).then(a => this.take(token, spot, a, count), () => {});', V, NOTHING)
m('end-without-deadline', 'receive.ts', 'this.page(token, before, 0, until)', 'this.page(token, before, 0)', V, NOTHING)
m('end-list-without-deadline', 'receive.ts', 'late = setTimeout(done, Math.min(until - Date.now(), 2 ** 31 - 1));', '', V, NOTHING)
m('end-list-deadline-unsaid', 'receive.ts', 'if (Date.now() >= until) throw new DeadlinePassed();\n    if (this.down', 'if (this.down', V, NOTHING)
m('end-far-deadline', 'receive.ts', 'Math.min(until - Date.now(), 2 ** 31 - 1)', 'until - Date.now()', V, LISTED)
m('end-stored-too-late', 'receive.ts', 'if (Date.now() >= until) throw new DeadlinePassed();\n        return await work();', 'return await work();', V, NOTHING)
m('end-missing-unsaid', 'receive.ts', 'if (!spot) throw new Gone({ status: 404 });', '', V, LISTED)
m('end-of-a-left-one', 'receive.ts', 'if (spot.last === from && this.spots.get(token) === spot) break;', 'if (spot.last === from) break;', V, LEFT)
m('end-refusal-ends-turns', 'receive.ts', 'done = mine.then(() => {}, () => {});', 'done = mine.then(() => {}); done.catch(() => {});', V, NOTHING)
m('end-not-waited-for', 'receive.ts', 'this.readers.add(reader);\n    return all;', 'return all;', V, STOPPED)

# --- what is done besides writing: to whom (nc-talk.ts)
DONE = 'a subscription with kinds forwards'
m('event-in-dropped', 'nc-talk.ts', 'if (own(chats, room.token)?.handler === "drop") return;', '', X, DONE)
m('event-by-token', 'nc-talk.ts', 'Object.keys(aliases).find(alias => aliases[alias] === room.token) ??', '', X, DONE)
m('event-by-title', 'nc-talk.ts', '?? `#${room.token}`;\n  await tell', '?? room.title;\n  await tell', X, DONE)
m('event-as-message', 'nc-talk.ts', '"nc-talk", { kind: e.kind }', '"nc-talk"', X, DONE)
m('kinds-unoffered', 'nc-talk.ts', '  selectors: { kinds: KINDS },\n', '', X, DONE)
m('kinds-left-out', 'nc-talk.ts', 'undefined, undefined, undefined, call.kinds);', 'undefined, undefined, undefined);', X, DONE)
m('kinds-from-before', 'nc-talk.ts', "call.kinds?.some(kind => kind !== \"messages\") ? receiver.atEnd(place.token, deadline, add) : add()", 'add()', X, DONE)
m('kinds-read-for-messages', 'nc-talk.ts', 'call.kinds?.some(kind => kind !== "messages") ?', 'true ?', X, DONE)
m('kinds-reason-unsaid', 'nc-talk.ts', ' || error instanceof CannotRead', '', X, DONE)

# --- a reaction, an edit, a deletion: how they are typed (parse.ts)
ONE = 'name one message by its id'
m('id-anything', 'parse.ts', 'typeof word === "string" && /^[1-9]\\d{0,18}$/.test(word)', 'typeof word === "string"', P, ONE)
m('id-any-number', 'parse.ts', '/^[1-9]\\d{0,18}$/', '/^\\d+$/', P, ONE)
m('id-forgotten-is-text', 'parse.ts', 'n > at + 1 && isId(word(at))', 'n > at + 1', P, ONE)
m('react-more-words', 'parse.ts', 'n === at + 2 && isId(word(at))', 'n >= at + 2 && isId(word(at))', P, ONE)
m('delete-more-words', 'parse.ts', 'n === at + 1 && isId(word(at))', 'n > at && isId(word(at))', P, ONE)
m('edit-in-default', 'parse.ts', '{ method: "edit", ...named, id: word(at)!', '{ method: "edit", id: word(at)!', P, ONE)
m('json-id-anything', 'parse.ts', 'm === "sub.delete" ? field<string>("id", words, "a subscription id") : messageId("id")', 'field<string>("id", words, "a subscription id")', P, ONE)
m('json-sub-id-a-number', 'parse.ts', 'm === "sub.delete" ? field<string>("id", words, "a subscription id") : messageId("id")', 'messageId("id")', P, ONE)
m('json-react-with-nothing', 'parse.ts', 'id === undefined || emoji === undefined ?', 'id === undefined ?', P, ONE)
m('json-edit-to-nothing', 'parse.ts', 'id === undefined || text === undefined ?', 'id === undefined ?', P, ONE)

# --- … whose post it is (routing.ts), asked before the server hears of it (nc-talk.ts)
RECORD, OWN = 'on record as its session', 'only for the session.s own posts'
m('posted-by-anyone', 'routing.ts', 'post?.to === session && post.until', 'post !== undefined && post.until', R, RECORD)
m('posted-for-ever', 'routing.ts', 'post?.to === session && post.until > Date.now()', 'post?.to === session', R, RECORD)
m('posted-anywhere', 'routing.ts', 'own(this.stored.posts, `${token}:${message}`)', 'Object.entries(this.stored.posts).find(([key]) => key.endsWith(`:${message}`))?.[1]', R, RECORD)
m('posted-first-part-only', '../shared/router.ts', '        next.messages[`${route.chat}:${mid}`] = { to: message.from,', '        if (chunk === answerChunks(text)[0]) next.messages[`${route.chat}:${mid}`] = { to: message.from,', R, 'every part of a long answer')
m('posted-for-ever-whole', 'routing.ts', 'post?.to === session && post.until > Date.now()', 'post?.to === session', X, 'a stop is quick')
m('edit-unguarded', 'nc-talk.ts', GUARD, GUARD.replace('!== "react"', '=== "delete"'), X, OWN)
m('delete-unguarded', 'nc-talk.ts', GUARD, GUARD.replace('!== "react"', '=== "edit"'), X, OWN)
m('react-guarded', 'nc-talk.ts', GUARD, GUARD.replace('call.method !== "react" && ', ''), X, OWN)
m('guard-spares-the-owner', 'nc-talk.ts', GUARD, GUARD.replace('!router', '!staff(e, name) && !router'), X, OWN)
m('guard-after-a-request', 'nc-talk.ts', GUARD, 'await absent(await login(cfg), place, deadline);\n  ' + GUARD, X, OWN)
m('act-anywhere', 'nc-talk.ts', 'if (why) return fail(why);\n  const request', 'const request', X, OWN)
m('edit-answers-bare', 'nc-talk.ts', '{ channel: named, token: `#${token}`, message_id', '{ channel: named, token, message_id', X, OWN)
m('edit-without-tag', 'nc-talk.ts', '`${call.text}\\n\\n#${await router.tag(e.from, cfg)}`', 'call.text', X, OWN)

# --- … and what became of it (nc-talk.ts)
ONCE = 'is sent once, and the answer says'
m('act-202-refused', 'nc-talk.ts', 'a.status > 299 || a.data === undefined', 'a.status > 201 || a.data === undefined', X, ONCE)
m('act-any-200', 'nc-talk.ts', 'a.status > 299 || a.data === undefined', 'a.status > 299', X, ONCE)
m('act-lost-as-unsent', 'nc-talk.ts', 'error.reached ? "it may have been done all the same, and asking again does no harm" : "nothing was changed"', '"nothing was changed"', X, ONCE)
m('act-unsent-as-lost', 'nc-talk.ts', 'error.reached ? "it may have been done all the same, and asking again does no harm" : "nothing was changed"', '"it may have been done all the same, and asking again does no harm"', X, ONCE)
m('act-missing-unsaid', 'nc-talk.ts', 'if (a.status === 404) return `there is no ${message} for the account (404)`;', '', X, ONCE)
m('act-no-emoji-unsaid', 'nc-talk.ts', 'a.status === 400 && method === "react"', 'false', X, OWN)
m('act-every-400-is-age', 'nc-talk.ts', '(method === "delete" || a.data?.error === "age")', 'true', X, ONCE)
m('act-old-deletion-unsaid', 'nc-talk.ts', '(method === "delete" || a.data?.error === "age")', 'a.data?.error === "age"', X, ONCE)
m('act-one-age-for-both', 'nc-talk.ts', 'method === "edit" ? 24 : 6', '24', X, ONCE)
m('act-deleted-as-too-old-server', 'nc-talk.ts', 'method === "edit" && a.data === undefined ?', 'method === "edit" ?', X, ONCE)
m('act-old-server-unsaid', 'nc-talk.ts', 'method === "edit" && a.data === undefined ?', 'false ?', X, ONCE)
m('act-again-5xx', 'talkapi.ts', '&& !first.maintenance && r.method === "GET"', '&& !first.maintenance && r.method !== "POST"', I, 'a read is asked again once')


def tests(file):
    """The names of a file's tests. One of them is made for each way a message can come, a stop among them."""
    text = (AGENTS / 'nc-talk' / file).read_text().replace('${how}', 'after a stop')
    return re.findall(r'\btest\(["`](.*?)["`], (?:async )?\(\)', text)


def misplaced(faults):
    """What keeps a fault from being tried: its place is gone or not the only one, or its test is."""
    for id, file, old, new, test, name in faults:
        found = (AGENTS / 'nc-talk' / file).read_text().count(old)
        if found != 1 or old == new:
            yield f'{id}: {file} has its place {found} times'
        for part in name.split('|'):
            if not any(re.search(part, t) for t in tests(test)):
                yield f'{id}: {test} has no test named "{part}"'


def bun(folder, test, env, name=None):
    """Runs a test file in a session of its own, so that stopping it leaves nothing running."""
    command = ['bun', 'test', f'./{test}', *(['--test-name-pattern', name] if name else [])]
    p = subprocess.Popen(command, cwd=folder, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, start_new_session=True)
    try:
        return p.communicate(timeout=90)[0], p.returncode
    except BaseException as e:
        os.killpg(p.pid, signal.SIGKILL)
        out = p.communicate()[0]
        if isinstance(e, subprocess.TimeoutExpired):
            return f'{out}\nstopped after 90 s', p.returncode
        raise


def broken(fault, scratch, env):
    """The verdict on one fault, tried in a copy of the agent beside the checkout's other folders."""
    id, file, old, new, test, name = fault
    root = scratch / id / 'src'
    (root / 'agents').mkdir(parents=True)
    for d in ('nc-talk', 'shared', 'telegram', 'slack'):
        # What reaches a broken shared file through a link would get the checkout's own, so then all are copies.
        if d == 'nc-talk' or file.startswith('../shared/'):
            shutil.copytree(AGENTS / d, root / 'agents' / d)
        else:
            (root / 'agents' / d).symlink_to(AGENTS / d)
    for d in ('clients', 'internal', 'testdata'):
        (root / d).symlink_to(TREE / 'src' / d)
    p = root / 'agents/nc-talk' / file
    p.write_text(p.read_text().replace(old, new))
    # The whole agent is started in "a person's Reply", which must then pass; the tests before it start their own.
    # The shared tests count at their end that every case of the vectors ran.
    first = {X: "a person's Reply", S: '^case '}.get(test)
    pattern = f'{first}|{name}' if first and not re.search(name, first) and name not in ('without its set-up', NEVER) else name
    start = time.monotonic()
    out, code = bun(root / 'agents/nc-talk', test, env, pattern)
    failed = re.findall(r'^\(fail\) (.*?)(?: \[[\d.]+ms\])?$', out, re.M)
    asserted = re.search(r'error: expect\(|not in time: |nothing was thrown', out)
    crashed = re.search(r'SyntaxError|Cannot find module|is not defined|Export named|Unexpected ', out)
    if failed and all(re.search(name, f) for f in failed) and asserted and not crashed:
        verdict = 'caught'
    else:
        verdict = 'SURVIVED' if code == 0 else 'UNCLEAR'
    return verdict, time.monotonic() - start, failed, out


def main():
    options = [a for a in sys.argv[1:] if a.startswith('-')]
    wanted = set(sys.argv[1:]) - set(options)
    unknown = [a for a in options if a != '--check'] + sorted(wanted - {x[0] for x in FAULTS})
    if unknown:
        sys.exit(f'unknown: {" ".join(unknown)}\n{__doc__}')
    faults = [x for x in FAULTS if not wanted or x[0] in wanted]
    assert len({x[0] for x in FAULTS}) == len(FAULTS), 'two faults have one id'
    if problems := list(misplaced(faults)):
        sys.exit('\n'.join(problems))
    if options:
        sys.exit(print(f'{len(faults)} faults, each with its place and its test'))
    start = time.monotonic()
    (TREE / 'tmp').mkdir(exist_ok=True)
    with tempfile.TemporaryDirectory(prefix='talk-mutants-', dir=TREE / 'tmp') as scratch:
        scratch = Path(scratch)
        built = subprocess.run(['go', 'build', '-o', scratch / 'bin/agent-busd', './cmd/agent-busd'], cwd=TREE / 'src', stderr=subprocess.PIPE, text=True)
        if built.returncode:
            sys.exit(f'the daemon for the tests does not build:\n{built.stderr}')
        env = {k: v for k, v in os.environ.items() if not k.startswith('AGENT_BUS_')} | {'SMOKE_BIN': str(scratch / 'bin')}
        with cf.ThreadPoolExecutor(8) as pool, cf.ThreadPoolExecutor(4) as few:
            files = sorted({x[4] for x in faults})
            for file, (out, code) in zip(files, pool.map(lambda f: bun(AGENTS / 'nc-talk', f, env), files)):
                if code:
                    sys.exit(f'{file} fails on the code as it is:\n{out[-3000:]}')
            missed = 0
            for fault, future in [(x, (few if x[4] == X else pool).submit(broken, x, scratch, env)) for x in faults]:
                verdict, took, failed, out = future.result()
                print(f'{verdict:9}{fault[0]:32}{took:5.1f} s  {"; ".join(failed)[:200]}', flush=True)
                if verdict != 'caught':
                    missed += 1
                    print('\n'.join(out.splitlines()[-25:]))
    print(f'{len(faults) - missed} of {len(faults)} caught in {time.monotonic() - start:.0f} s')
    sys.exit(missed > 0)


if __name__ == '__main__':
    main()
