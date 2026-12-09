import { expect, test } from "bun:test";
import { agentStatus, StatusAnswer } from "../agent-status.tsx";
import { clearMetadataCache } from "../agent-metadata.tsx";
import { render } from "../jsx.ts";
import type { Ctx } from "../ctx.ts";

test("viewed agent status is bounded, escaped, and absent when unsupported or offline", async () => {
  let body = "ok: <img src=x onerror=alert(1)>";
  let readers = 1, calls = 0;
  const ctx = {q:()=>"#bus", lookup:async()=>({name:"#bus",kind:"agent",readers}), call:async(name:string, input:string, wait:number, ask:string)=>{
    calls++; expect(name).toBe("#bus"); expect(input).toBe(""); expect(wait).toBeLessThanOrEqual(2000);
    if (ask === "help") return {kind:"answer",body:"Help\nAsks: status"};
    expect(ask).toBe("status");
    return {kind:"answer",body};
  }} as unknown as Ctx;
  let page = await (await agentStatus(ctx)).text();
  expect(page).toContain('class="pill tone-ok"');
  expect(page).toContain("&lt;img"); expect(page).not.toContain("<img");
  body = "unsupported: status";
  expect(await (await agentStatus(ctx)).text()).toBe("");
  readers=0; const before=calls;
  expect(await (await agentStatus(ctx)).text()).toBe(""); expect(calls).toBe(before);
  expect(render(StatusAnswer({body:"surprise: detail"}))).toContain('tone-muted');
  for(const [word,tone] of [["degraded","warn"],["failed","bad"],["starting","neutral"],["stopping","neutral"],["unknown","muted"]])
    expect(render(StatusAnswer({body:`${word}: detail`}))).toContain(`tone-${tone}`);
});

test("a retired reading flag never triggers an agent status call", async () => {
  let calls=0;
  const ctx={q:()=>"#fixture",lookup:async()=>({name:"#fixture",kind:"agent",reading:true,readers:0}),call:async()=>{calls++;return {kind:"answer",body:"ok"};}} as unknown as Ctx;
  expect(await (await agentStatus(ctx)).text()).toBe("");
  expect(calls).toBe(0);
});

test("a direct status request never asks a help-only agent for status", async () => {
  clearMetadataCache();
  const asks: string[] = [];
  const ctx = { q: () => "#bare", lookup: async () => ({ name: "#bare", kind: "agent", readers: 1 }),
    call: async (_name: string, _body: string, _wait: number, ask: string) => {
      asks.push(ask);
      return { kind: "answer", body: ask === "help" ? "Plain help" : "ok: unexpected probe" };
    } } as unknown as Ctx;
  expect(await (await agentStatus(ctx)).text()).toBe("");
  expect(asks).toEqual(["help"]);
});
