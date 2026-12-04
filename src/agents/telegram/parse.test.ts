import { expect, test } from "bun:test";
import { help } from "./help.ts";
import { isChat, maxLimit, methods, parseCall } from "./parse.ts";

// TG.2 (Plans/R1.0-Release/done/telegram/TODO.md): the text form and the JSON
// form parse to one call; the optional chat follows the README's first-word
// rule; anything unknown or malformed is help.

const case_ = (body: string, json: string, want: any) => {
  expect(parseCall(body)).toEqual(want);
  expect(parseCall(json)).toEqual(want);
};

test("every method parses from both forms to the same call", () => {
  case_("post #dev hello there", `{"method":"post","channel":"#dev","text":"hello there"}`, { method: "post", channel: "#dev", text: "hello there" });
  case_("post hello there", `{"method":"post","text":"hello there"}`, { method: "post", text: "hello there" });
  case_("read", `{"method":"read"}`, { method: "read", limit: 20 });
  case_("read #dev 5", `{"method":"read","channel":"#dev","limit":5}`, { method: "read", channel: "#dev", limit: 5 });
  case_("channels", `{"method":"channels"}`, { method: "channels" });
  case_("channels dev", `{"method":"channels","filter":"dev"}`, { method: "channels", filter: "dev" });
  case_("channel #dev", `{"method":"channel","channel":"#dev"}`, { method: "channel", channel: "#dev" });
  case_("users", `{"method":"users"}`, { method: "users" });
  case_("users alice", `{"method":"users","filter":"alice"}`, { method: "users", filter: "alice" });
  case_("user @alice", `{"method":"user","who":"@alice"}`, { method: "user", who: "@alice" });
  case_("react #dev 42 👍", `{"method":"react","channel":"#dev","id":42,"emoji":"👍"}`, { method: "react", channel: "#dev", id: "42", emoji: "👍" });
  case_("edit #dev 42 new text", `{"method":"edit","channel":"#dev","id":42,"text":"new text"}`, { method: "edit", channel: "#dev", id: "42", text: "new text" });
  case_("delete #dev 42", `{"method":"delete","channel":"#dev","id":42}`, { method: "delete", channel: "#dev", id: "42" });
  case_("sub add #dev #target relay", `{"method":"sub.add","channel":"#dev","target":"#target","filter":"relay"}`, { method: "sub.add", channel: "#dev", target: "#target", filter: "relay" });
  case_("sub add #dev #target", `{"method":"sub.add","channel":"#dev","target":"#target"}`, { method: "sub.add", channel: "#dev", target: "#target" });
  case_("sub list", `{"method":"sub.list"}`, { method: "sub.list" });
  case_("sub delete 3", `{"method":"sub.delete","id":"3"}`, { method: "sub.delete", id: "3" });
  case_("refused", `{ "method":"refused" }`, { method: "refused" });
  case_("whoami", `{"method":"whoami"}`, { method: "whoami" });
  case_("help", `{"method":"help"}`, { method: "help" });
});

test("the first word of post and read is a chat only when it names one", () => {
  // #alias, @alias and integers are chats; a bare word is the text's start.
  expect(parseCall("post 12345 hi")).toEqual({ method: "post", channel: "12345", text: "hi" });
  expect(parseCall("post -1001234567890 hi")).toEqual({ method: "post", channel: "-1001234567890", text: "hi" });
  expect(parseCall("post @alice hi")).toEqual({ method: "post", channel: "@alice", text: "hi" });
  expect(parseCall("post hello")).toEqual({ method: "post", text: "hello" });
  expect(parseCall("post hello world")).toEqual({ method: "post", text: "hello world" });
  expect(isChat("#dev") && isChat("@dev") && isChat("-5") && isChat("5")).toBe(true);
  expect(isChat("dev") || isChat("5x") || isChat("")).toBe(false);
  // A bare `read` reads the default; `read hello` is malformed, not a chat.
  expect(parseCall("read")).toEqual({ method: "read", limit: 20 });
  expect(parseCall("read hello")).toEqual({ method: "help" });
  expect(parseCall("read hello 5")).toEqual({ method: "help" });
  // The tail keeps the original bytes: spaces, tabs and newlines.
  expect(parseCall("post #dev line1\n  line2\t")).toEqual({ method: "post", channel: "#dev", text: "line1\n  line2" });
  // The JSON chat must name a chat too: a bare word is no call at all.
  expect(parseCall(`{"method":"post","channel":"hello","text":"x"}`)).toEqual({ method: "help" });
});

test("limits are bounded and typed", () => {
  expect(parseCall("read #dev 200").limit).toBe(200);
  expect(maxLimit).toBe(200);
  expect(parseCall("read #dev 0")).toEqual({ method: "help" });
  expect(parseCall("read #dev 201")).toEqual({ method: "help" });
  expect(parseCall(`{"method":"read","channel":"#dev","limit":0}`)).toEqual({ method: "help" });
  expect(parseCall(`{"method":"read","limit":"five"}`)).toEqual({ method: "help" });
});

test("unknown or malformed is help — never a guess", () => {
  for (const body of [
    "", "  ", "--help", "help me", "POST #dev hi", "nonsense", "post", "read a b c d",
    "not json {", `{}`, `{"method":42}`, `[]`, `{"method":"post","text":""}`,
    `{"method":"read","channel":"#dev","limit":1e9}`, `{"method":"wat"}`,
  ]) {
    expect(parseCall(body)).toEqual({ method: "help" });
  }
  expect(parseCall("post")).toEqual({ method: "help" }); // no text at all
  // --help is the ask, and help answers it too.
  expect(parseCall("--help")).toEqual({ method: "help" });
  // A JSON key the method does not take is refused by name (tg5 P3-3).
});

test("help and the parser list the same set (tg1-review P3-2)", () => {
  const samples: Record<string, string> = {
    "post": "post #d hi", "read": "read #d", "channels": "channels", "channel": "channel #d",
    "users": "users", "user": "user @a", "react": "react #d 5 👍", "edit": "edit #d 5 hi",
    "delete": "delete #d 5", "sub add": "sub add #d #t", "sub list": "sub list",
     "sub delete": "sub delete 1", "whoami": "whoami", "refused": "refused", "help": "help",
  };
  // The parser accepts a sample for every method it knows.
  for (const m of methods) {
    const parsed = parseCall(samples[m]!);
    expect(parsed.method.replace(".", " ")).toBe(m);
  }
  // Human help uses text spelling and leaves help itself in the footer.
  const listed = [...help.split("\nArguments")[0]!.matchAll(/^(?:\[destructive\] )?([a-z]+(?: [a-z]+)?)(?:[ <:]|$)/gm)]
    .map(m => m[1]!).filter(name => methods.includes(name.replace(".", " ") as any));
  expect(listed.sort()).toEqual(methods.filter(m => m !== "help").sort());
});


test("unknown subscription methods do not produce operations", () => {
  for (const body of ['sub edit abc target=#other', '{"method":"sub.edit","id":"abc","target":"#other"}']) {
    const result = parseCall(body);
    expect(result.method).toBe("help");
  }
});

test("post's buttons are JSON only, bounded, and refused by name", () => {
  const post = (buttons: unknown) => parseCall(JSON.stringify({ method: "post", text: "hi", buttons }));
  const row = (n: number, at = 0) => Array.from({ length: n }, (_, i) => ({ text: `B${at + i}`, data: `d${at + i}` }));
  expect(post([[{ text: "Yes", data: "yes" }, { text: "No", data: "no" }]])).toEqual({ method: "post", text: "hi", buttons: [[{ text: "Yes", data: "yes" }, { text: "No", data: "no" }]] });
  // 64 bytes of data is Telegram's bound, counted in UTF-8 bytes: 32 two-byte characters fit, 33 do not.
  expect(post([[{ text: "A", data: "x".repeat(64) }]])).toMatchObject({ method: "post" });
  expect(post([[{ text: "A", data: "x".repeat(65) }]])).toEqual({ method: "help", why: "a button's data is 1-64 bytes" });
  expect(post([[{ text: "A", data: "é".repeat(32) }]])).toMatchObject({ method: "post" });
  expect(post([[{ text: "A", data: "é".repeat(33) }]])).toEqual({ method: "help", why: "a button's data is 1-64 bytes" });
  expect(post([[{ text: "A", data: "" }]])).toEqual({ method: "help", why: "a button's data is 1-64 bytes" });
  expect(post([[{ text: "A", data: "same" }], [{ text: "B", data: "same" }]])).toEqual({ method: "help", why: "each button's data is distinct within the post" });
  expect(post([[{ text: "x".repeat(64), data: "a" }]])).toMatchObject({ method: "post" });
  expect(post([[{ text: "x".repeat(65), data: "a" }]])).toEqual({ method: "help", why: "a button's text is 1-64 characters on one line" });
  expect(post([[{ text: "two\nlines", data: "a" }]])).toEqual({ method: "help", why: "a button's text is 1-64 characters on one line" });
  expect(post([[{ text: " ", data: "a" }]])).toEqual({ method: "help", why: "a button's text is 1-64 characters on one line" });
  expect(post([row(8)])).toMatchObject({ method: "post" });
  expect(post([row(9)])).toEqual({ method: "help", why: "a buttons row holds at most 8 buttons" });
  expect(post([row(8), row(8, 8)])).toMatchObject({ method: "post" });
  expect(post([row(8), row(8, 8), row(1, 16)])).toEqual({ method: "help", why: "a post holds at most 16 buttons" });
  expect(post([[{ text: "A", data: "a", url: "https://x" }]])).toEqual({ method: "help", why: 'a button takes no "url"' });
  expect(post([[{ text: "A", data: "a", "": 1 }]])).toEqual({ method: "help", why: 'a button takes no ""' });
  expect(parseCall(JSON.stringify({ method: "post", text: "hi", "": 1 }))).toEqual({ method: "help", why: 'post takes no ""' });
  expect(post([])).toEqual({ method: "help", why: "buttons takes a non-empty list of rows" });
  expect(post([[]])).toEqual({ method: "help", why: "each buttons row is a non-empty list" });
  expect(post([["Yes"]])).toEqual({ method: "help", why: "each button is an object with text and data" });
  // The text form has no buttons: the words are the message.
  expect(parseCall('post hi [[{"text":"Yes","data":"yes"}]]')).toEqual({ method: "post", text: 'hi [[{"text":"Yes","data":"yes"}]]' });
});

test("sub add refuses the shared chat selectors Telegram does not offer, by name, but keeps an =-filter", () => {
  // Telegram supplies none of from=/mentions=/thread-reply= facts, so a leading
  // one of those is refused BY NAME, never silently folded into the filter.
  expect(parseCall("sub add #dev #target mentions=@ann")).toEqual({ method: "help", why: "mentions= is not supported by this agent" });
  expect(parseCall("sub add #dev #target thread-reply=@bot")).toEqual({ method: "help", why: "thread-reply= is not supported by this agent" });
  expect(parseCall("sub add #dev #target from=U1")).toEqual({ method: "help", why: "from= is not supported by this agent" });
  // The JSON form already refuses unknown keys by name.
  expect(parseCall(`{"method":"sub.add","channel":"#dev","target":"#target","mentions":["U9"]}`))
    .toEqual({ method: "help", why: `sub.add takes no "mentions"` });
  // A filter that merely contains an = sign (x=y) stays a filter.
  expect(parseCall("sub add #dev #target a=b")).toEqual({ method: "sub.add", channel: "#dev", target: "#target", filter: "a=b" });
  expect(parseCall("sub add #dev #target relay x=y")).toEqual({ method: "sub.add", channel: "#dev", target: "#target", filter: "relay x=y" });
});
