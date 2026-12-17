import { readdirSync } from "node:fs";
import { dirname, join } from "node:path";
import { Bus } from "../mcp/bus.ts";
import { rowsIn } from "./smoke-rows.ts";

export async function restartChecks(launcher: string, cwd: string, env: NodeJS.ProcessEnv, check: (name: string, ok: boolean) => void) {
 const runtime = env.TEST_RUNTIME!;
 const rows = rowsIn;
 const until = async (f:()=>boolean, ms=12000) => { const end=Date.now()+ms; while(!f() && Date.now()<end) await Bun.sleep(20); return f(); };
 const launch = (suffix:string, flags:string[], extra:NodeJS.ProcessEnv={}) => {
  const file=env.TEST_EVENTS+"-restart-"+suffix;
  const state=env.XDG_STATE_HOME+"-restart-"+suffix;
  const proc=Bun.spawn([launcher,...flags,"restart prompt"],{cwd,env:{...env,XDG_STATE_HOME:state,TEST_EVENTS:file,TEST_RESTART_CHECK:"1",TEST_HOLD:"",AGENT_BUS_NAME:`#${runtime}/restart-${process.pid}-${suffix}@srv1`,...extra},stdout:"pipe",stderr:"pipe"});
  let output="";
  const capture=async(stream:ReadableStream<Uint8Array>)=> {for await(const data of stream) output+=new TextDecoder().decode(data);};
  const captured=Promise.all([capture(proc.stdout),capture(proc.stderr)]);
  return {proc,file,state,output:()=>output,captured};
 };
 const stop=async(r:ReturnType<typeof launch>)=>{
  if(r.proc.exitCode===null) r.proc.kill("SIGTERM");
  await r.proc.exited; await r.captured;
  const pids=rows(r.file).filter(e=>e.kind==="argv" || e.kind==="mcp-pid").map(e=>e.kind==="mcp-pid"?e.data:e.pid);
  const alive=()=>pids.filter(pid=>{try{process.kill(pid,0);return true;}catch{return false;}});
  await until(()=>alive().length===0,2000);
  check(`${runtime} restart cleanup leaves no runtime children`,alive().length===0);
  for(const pid of alive()) try{process.kill(pid,"SIGKILL");}catch{}
 };
 const r=launch("three",["--restart=1"],{TEST_CRASH_SIGNAL:"1"});
 try {
  const ready=await until(()=>rows(r.file).filter(e=>e.kind==="identity").length>=3 || r.proc.exitCode!==null);
  const all=rows(r.file), identities=all.filter(e=>e.kind==="identity"), exits=all.filter(e=>e.kind==="runtime-exit");
  check(`${runtime} SIGKILL restarts three times under one fixed name`,ready && identities.length===3 && new Set(identities.map(e=>e.data.name)).size===1);
  check(`${runtime} restart observes a non-core-dumping signal`,(r.output().match(/exited \(SIGKILL\)/g) ?? []).length===2);
  const tuis=all.filter(e=>e.kind==="argv" && e.data.includes("restart prompt"));
  check(`${runtime} restart retains user arguments and keeps launcher flags private`,tuis.length===3 && tuis.every(e=>!e.data.some((a:string)=>a.startsWith("--restart"))));
  const sessionFlag = runtime === "claude" ? "--resume" : runtime === "codex" ? "resume" : "--session";
  const expectedSession = runtime === "claude" ? "11111111-1111-4111-8111-111111111111" : `${runtime}-session`;
  check(`${runtime} restart continues the same session`,tuis.length===3 && tuis.slice(1).every(e=>e.data[e.data.indexOf(sessionFlag)+1]===expectedSession));
  check(`${runtime} restart waits before each relaunch`,exits.length===2 && tuis.length===3 && tuis.slice(1).every((e,i)=>e.at-exits[i].at>=[1000,2000][i]!));
  check(`${runtime} restart reports its growing delay and attempt`, r.output().includes("restarting in 1s (attempt 1/10)") && r.output().includes("restarting in 2s (attempt 2/10)"));
  if(runtime!=="claude") check(`${runtime} restart reuses its one background server`, all.filter(e=>e.kind==="argv" && ["serve","app-server"].includes(e.data[0])).length===1);
  if(identities.length!==3) console.log(r.output());
 } finally { await stop(r); }
 const waiting=launch("interrupt",["--restart"]);
 try {
  check(`${runtime} restart announces the default wait`,await until(()=>waiting.output().includes("restarting in 30s (attempt 1/10) — Ctrl-C to stop")));
  check(`${runtime} keeps the name locks during the wait`,readdirSync(join(waiting.state,"agent-bus/sessions")).some(f=>f.endsWith(".lock")));
  waiting.proc.kill("SIGINT");
  const done=await until(()=>waiting.proc.exitCode!==null,3000);
  check(`${runtime} Ctrl-C during restart wait ends without another start`,done && await waiting.proc.exited===130 && rows(waiting.file).filter(e=>e.kind==="identity").length===1);
  check(`${runtime} Ctrl-C releases launcher locks`,done && !readdirSync(join(waiting.state,"agent-bus/sessions")).some(f=>f.endsWith(".lock")));
 } finally { await stop(waiting); }
 const taken=launch("taken",["--restart=2"]);
 const owner=new Bus(env), cancelReaders=new AbortController();
 const readers: Promise<unknown>[]=[];
 try {
  check(`${runtime} identity-refusal fixture reaches its restart wait`,await until(()=>taken.output().includes("restarting in 2s")));
  const name=rows(taken.file).find(row=>row.kind==="identity")?.data.name;
  if(name){
   const competing=await owner.as(name);
   // Filtered readers can coexist with the launcher's own push reader.
   // Two hold the refusal condition even during a push long-poll gap.
   for(const topic of ["identity-proof-1","identity-proof-2"]) readers.push(competing.consume({topic,wait:"10s"},cancelReaders.signal).catch(()=>{}));
   let attached=false;
   for(let attempt=0;attempt<50;attempt++){
    if(((await owner.ls()).find(record=>record.name===name)?.readers ?? 0)>=2){attached=true;break;}
    await Bun.sleep(20);
   }
   check(`${runtime} restart fixture has competing readers`,attached);
  }
  const done=await until(()=>taken.proc.exitCode!==null,5000);
  check(`${runtime} restart refuses a taken identity without another runtime start`,done && await taken.proc.exited!==0 && taken.output().includes("already live or no longer reserved") && rows(taken.file).filter(row=>row.kind==="identity").length===1);
 } finally {cancelReaders.abort();await Promise.all(readers);await stop(taken);}
 const clean=launch("clean",["--restart=1"],{TEST_EXIT:"0"});
 try {
  const done=await until(()=>clean.proc.exitCode!==null,6000);
  check(`${runtime} clean exit never restarts`,done && await clean.proc.exited===0 && rows(clean.file).filter(e=>e.kind==="identity").length===1 && !clean.output().includes("restarting in"));
 } finally {await stop(clean);}
 if(runtime!=="claude") {
  const server=launch("server",["--restart=1"],{TEST_KILL_SERVER:"1"});
  try {
   const done=await until(()=>server.proc.exitCode!==null,6000);
   check(`${runtime} background server exit ends without restart`,done && await server.proc.exited!==0 && !server.output().includes("restarting in") && rows(server.file).filter(e=>e.kind==="server-ready").length===1);
  } finally {await stop(server);}
 }

 // ab_reset: the session's own call, through the real face, starts a new
 // conversation under the same name, without --restart and without its prompt.
 // Claude's reset runs in an account home of its own: the transcripts it writes must not become another check's newest.
 const resetHome=join(dirname(env.XDG_STATE_HOME!),`${runtime}-reset-home`);
 const resetEnv={TEST_RESET:"1",TEST_EXIT:"0",...(runtime==="claude" ? {CLAUDE_CONFIG_DIR:resetHome} : {})};
 const reset=launch("reset",[],resetEnv);
 try {
  const done=await until(()=>reset.proc.exitCode!==null,20000);
  const all=rows(reset.file), identities=all.filter(e=>e.kind==="identity");
  const tuis=all.filter(e=>e.kind==="argv" && !["serve","app-server","plugin"].includes(e.data[0]));
  const answer=all.find(e=>e.kind==="reset-answer")?.data;
  const answerText=String(answer?.content?.[0]?.text ?? "");
  check(`${runtime} ab_reset answers the session before it stops`,!!answer && !answer.isError && answerText.includes("reset accepted"));
  check(`${runtime} ab_reset starts one new run under the same name and exits with it`,done && await reset.proc.exited===0 && identities.length===2 && identities[0].data.name===identities[1].data.name);
  const sessionOf=(argv:string[])=>runtime==="claude" ? argv[argv.indexOf(argv.includes("--session-id") ? "--session-id" : "--resume")+1] : runtime==="codex" ? (argv.includes("resume") ? argv[argv.indexOf("resume")+1] : "fresh") : argv[argv.indexOf("--session")+1];
  const before=tuis[0] ? sessionOf(tuis[0].data) : undefined, after=tuis[1] ? sessionOf(tuis[1].data) : undefined;
  const fresh=runtime==="claude" ? /^[0-9a-f-]{36}$/.test(after ?? "") && tuis[1]?.data.includes("--session-id") : runtime==="codex" ? after==="fresh" : after==="opencode-reset-session";
  check(`${runtime} ab_reset runs a new conversation, not the previous one`,tuis.length===2 && !!before && before!==after && !!fresh);
  check(`${runtime} ab_reset never replays the startup prompt`,tuis.length===2 && tuis[0].data.includes("restart prompt") && !tuis[1].data.includes("restart prompt"));
  // An answer of its own, read by the new run's process, never the first run's answer left on disk.
  check(`${runtime} the new conversation receives bus messages`,tuis.length===2 && tuis.every(t=>all.some(e=>e.kind==="delivered" && e.pid===t.pid && String(e.data).includes("launcher-answer"))));
  check(`${runtime} ab_reset says it on the terminal without raw control bytes`,reset.output().includes("fixture reset") && !reset.output().includes("fixture reset\x1b") && /new (session|Codex thread)/.test(reset.output()));
  if(runtime==="codex") check("codex ab_reset binds the fresh thread, never the retired one",all.some(e=>e.kind==="turn/start" && e.data?.threadId==="codex-reset-thread"));
  // The retired conversation's own turn is stopped, and shown stopped, before the new one starts.
  const secondAt=tuis[1]?.at ?? 0;
  if(runtime==="codex") check("codex ab_reset never reads the full thread history",!all.some(e=>e.kind==="include-turns"));
  if(runtime==="codex" && !all.some(e=>e.kind==="turn/start" && e.data?.threadId==="codex-reset-thread"))
   console.log(JSON.stringify(all.filter(e=>/^(turn|thread)\//.test(e.kind)).map(e=>[e.kind,e.data?.threadId])));
  if(runtime==="codex") check("codex ab_reset interrupts the retired thread's running turn before the new run",
   all.some(e=>e.kind==="turn/interrupt" && e.data?.threadId==="codex-session" && e.data?.turnId==="turn-live" && e.at<=secondAt));
  if(runtime==="opencode") {
   const http=all.filter(e=>e.kind==="http" && e.data.method==="POST");
   const interrupt=http.find(e=>e.data.path==="/api/session/opencode-session/interrupt" && e.data.query==="?resume=false");
   const idle=http.find(e=>e.data.path==="/api/experimental/session/opencode-session/wait");
   check("opencode ab_reset interrupts the retired session and waits for it to be idle before the new run",!!interrupt && !!idle && interrupt.at<=idle.at && idle.at<=secondAt);
  }
  // The face of the new run is bound to the new session: a different id would read as a fork of it.
  if(runtime!=="codex") check(`${runtime} the new run's face is bound to the new session id`,identities.length===2 && identities[0].data.sessionId===before && identities[1].data.sessionId===after);
  if(!done || identities.length!==2) console.log(reset.output());
 } finally {await stop(reset);}
 if(runtime==="claude") {
  // The next plain start resumes the conversation the reset began, under the same name.
  const after=rows(reset.file).filter(e=>e.kind==="argv" && e.data[0]!=="plugin").map(e=>e.data).at(-1) ?? [];
  const id=after[after.indexOf("--session-id")+1];
  const next=launch("reset-next",[],{XDG_STATE_HOME:reset.state,TEST_EXIT:"0",CLAUDE_CONFIG_DIR:resetHome,AGENT_BUS_NAME:`#claude/restart-${process.pid}-reset@srv1`});
  try {
   const done=await until(()=>next.proc.exitCode!==null,12000);
   const argv=rows(next.file).find(e=>e.kind==="argv" && e.data[0]!=="plugin")?.data ?? [];
   check("claude the next start resumes the session the reset began",done && !!id && argv[argv.indexOf("--resume")+1]===id);
  } finally {await stop(next);}
  // A quit in the grace second is the person's quit: the launcher ends, nothing restarts.
  const quit=launch("reset-quit",[],{TEST_RESET:"1",TEST_RESET_QUIT:"1",TEST_EXIT:"0",CLAUDE_CONFIG_DIR:resetHome+"-quit"});
  try {
   const done=await until(()=>quit.proc.exitCode!==null,12000);
   check("claude a quit before the launcher stops the session drops the reset",done && await quit.proc.exited===0 && rows(quit.file).filter(e=>e.kind==="identity").length===1 && quit.output().includes("quit before its reset"));
  } finally {await stop(quit);}
 }
 if(runtime==="opencode") {
  // A step that fails puts the binding back and resumes the previous session, saying so.
  const failed=launch("reset-fail",[],{TEST_RESET:"1",TEST_RESET_FAIL:"1",TEST_EXIT:"0"});
  try {
   const done=await until(()=>failed.proc.exitCode!==null,20000);
   const all=rows(failed.file), identities=all.filter(e=>e.kind==="identity");
   const tuis=all.filter(e=>e.kind==="argv" && e.data[0]!=="serve");
   check("opencode a failed reset resumes the previous session and says it is no reset",done && await failed.proc.exited===0
    && failed.output().includes("FAILED") && failed.output().includes("resuming the previous session opencode-session, not a new one")
    && tuis.length===2 && tuis[1].data[tuis[1].data.indexOf("--session")+1]==="opencode-session" && !tuis[1].data.includes("restart prompt")
    && identities.length===2 && identities[1].data.sessionId==="opencode-session"
    && tuis.every(t=>all.some(e=>e.kind==="delivered" && e.pid===t.pid && String(e.data).includes("launcher-answer"))));
  } finally {await stop(failed);}
 }

 const once=launch("once",[]);
 try {
  const done=await until(()=>once.proc.exitCode!==null,6000);
  check(`${runtime} no restart flag exits once`,done && await once.proc.exited===17 && rows(once.file).filter(e=>e.kind==="identity").length===1);
 } finally {await stop(once);}
}
