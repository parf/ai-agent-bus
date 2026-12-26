import { existsSync, mkdirSync, readdirSync, rmSync, writeFileSync } from "node:fs";
import { connect, createServer, type Socket } from "node:net";
import { dirname, join } from "node:path";
import { Bus } from "../mcp/bus.ts";
import { rowsIn } from "./smoke-rows.ts";

// The run's bus behind a socket of its own, so that it can go away for one launcher alone. "silent" takes calls and
// answers none, as a daemon that hangs.
async function busOf(path: string) {
 const open=new Set<Socket>(), real=process.env.AGENT_BUS_ADDR!;
 let silent=false;
 const server=createServer(c=>{
  open.add(c); c.on("error",()=>{}); c.on("close",()=>open.delete(c));
  if(silent) { c.resume(); return; }
  const up=/^http:/.test(real) ? connect(Number(new URL(real).port),new URL(real).hostname) : connect(real);
  open.add(up); up.on("error",()=>c.destroy()); up.on("close",()=>{open.delete(up);c.destroy();}); c.on("close",()=>up.destroy());
  c.pipe(up); up.pipe(c);
 });
 const cut=()=>{for(const s of open) s.destroy();};
 const listen=()=>new Promise<void>(ok=>server.listen(path,()=>ok()));
 const close=()=>new Promise<void>(ok=>{server.close(()=>ok()); cut(); rmSync(path,{force:true});});
 await listen();
 return {away:async(how:"gone"|"silent")=>{ if(how==="gone") await close(); else {silent=true;cut();} },
  back:async()=>{ if(!server.listening) await listen(); else {silent=false;cut();} }, close:async()=>{ if(server.listening) await close(); }};
}

export async function restartChecks(launcher: string, cwd: string, env: NodeJS.ProcessEnv, check: (name: string, ok: boolean) => void) {
 // ab_reset with an account (docs/06-launchers.md#reset-to-another-account): started on -4 under an original home,
 // the session moves to account 2's existing home and stays there; a missing home, a bad number and a launcher
 // that never said it can switch are refused before anything stops.
 const accountChecks = async () => {
  const origin=join(dirname(env.XDG_STATE_HOME!),"account-homes",".claude"), slug=cwd.replace(/[^a-zA-Z0-9]/g,"-");
  for(const n of ["4","2"]) mkdirSync(origin+n,{recursive:true});
  const descr="fixture worker — implementation, account claude-4";
  const scripts={CLAUDE_CONFIG_DIR:origin,REALTY_ACCOUNT:"claude-4",RG_ACCOUNT:"claude-4"};
  const owner=new Bus(env);
  const moved=launch("account",["-4","--restart=1","--descr",descr],{...scripts,TEST_RESET:"1",TEST_RESET_ACCOUNT:"2",TEST_RESET_CRASH:"1",TEST_EXIT:"0"},false);
  try {
   const done=await until(()=>moved.proc.exitCode!==null,25000);
   const all=rows(moved.file), envs=all.filter(e=>e.kind==="account-env").map(e=>e.data), identities=all.filter(e=>e.kind==="identity");
   const tuis=all.filter(e=>e.kind==="argv" && e.data[0]!=="plugin").map(e=>e.data);
   const answer=all.find(e=>e.kind==="reset-answer")?.data;
   const id=tuis[1]?.[tuis[1].indexOf("--session-id")+1];
   check("claude ab_reset with an account answers which account the new conversation runs on",!!answer && !answer.isError && String(answer.content?.[0]?.text).includes("on Claude account 2"));
   check("claude ab_reset moves the session to the account's existing home, without appending twice, and keeps the name",done && await moved.proc.exited===0
    && envs.length===3 && envs[0]?.home===origin+"4" && envs[1]?.home===origin+"2" && identities.length===3 && new Set(identities.map(e=>e.data.name)).size===1);
   check("claude the new conversation's transcript is in the new account's home only",!!id && /^[0-9a-f-]{36}$/.test(id) && envs[1]?.sessionId===id && envs[0]?.sessionId!==id
    && existsSync(join(origin+"2","projects",slug,id+".jsonl")) && !existsSync(join(origin+"4","projects",slug,id+".jsonl")));
   const plugin=all.filter(e=>e.kind==="argv" && e.data[0]==="plugin").map(e=>all.find(c=>c.kind==="config-dir" && c.pid===e.pid)?.data);
   check("claude ab_reset installs the channel plugin in the new home before the new conversation starts",plugin.includes(origin+"2") && existsSync(join(origin+"2","plugins","installed_plugins.json")));
   check("claude ab_reset moves REALTY_ACCOUNT and RG_ACCOUNT with the account and tells the shell it can switch",envs.length===3
    && envs[0]?.realty==="claude-4" && envs[0]?.rg==="claude-4" && envs.slice(1).every(e=>e.realty==="claude-2" && e.rg==="claude-2") && envs.every(e=>e.capable==="1"));
   const record=(await owner.ls()).find(r=>r.name===identities[0]?.data.name);
   check("claude ab_reset moves only the description's account suffix, in the record and the session",identities[0]?.data.label===descr
    && identities.slice(1).every(e=>e.data.label==="fixture worker — implementation, account claude-2") && record?.descr==="fixture worker — implementation, account claude-2");
   check("claude a crash after an account reset restarts on the new account and conversation",tuis.length===3 && envs[2]?.home===origin+"2" && tuis[2]?.[tuis[2].indexOf("--resume")+1]===id);
   check("claude the terminal names both accounts of the reset",moved.output().includes(`account 4 → 2: ${origin}2`));
   if(!done || envs.length!==3) console.log(moved.output());
  } finally {await stop(moved);}
  // A record description that is not the scripts' form is kept as written.
  const plain=launch("account-plain",["-4","--descr","my own purpose"],{...scripts,TEST_RESET:"1",TEST_RESET_ACCOUNT:"2",TEST_EXIT:"0"},false);
  try {
   const done=await until(()=>plain.proc.exitCode!==null,20000);
   const identities=rows(plain.file).filter(e=>e.kind==="identity");
   const record=(await owner.ls()).find(r=>r.name===identities[0]?.data.name);
   check("claude ab_reset keeps an arbitrary description byte for byte",done && identities.length===2 && identities.every(e=>e.data.label==="my own purpose") && record?.descr==="my own purpose");
  } finally {await stop(plain);}
  const refused=launch("account-refused",["-4"],{...scripts,TEST_RESET:"1",TEST_RESET_REFUSED:"7,3,1",TEST_RESET_ONLY_REFUSED:"1",TEST_EXIT:"0"},false);
  try {
   const done=await until(()=>refused.proc.exitCode!==null,15000);
   const all=rows(refused.file), answers=all.filter(e=>e.kind==="reset-refused").map(e=>({error:!!e.data.isError,text:String(e.data.content?.[0]?.text)}));
   check("claude ab_reset refuses an account outside 1 to 5 in the face",answers[0]?.error===true && answers[0]?.text.startsWith("account must be an integer from 1 to 5"));
   // Account 1 is the original home itself; here it does not exist either.
   check("claude ab_reset refuses an account whose home does not exist, and makes none",answers.length===3 && answers.slice(1).every(a=>a.error && a.text.includes("has no home") && a.text.includes("nothing was reset"))
    && answers[1]?.text.includes(origin+"3") && answers[2]?.text.includes(`at ${origin};`) && !existsSync(origin+"3") && !existsSync(origin));
   check("claude a refused account reset stops nothing",done && await refused.proc.exited===0 && all.filter(e=>e.kind==="identity").length===1);
  } finally {await stop(refused);}
  // A step that fails after the switch began (here the plugin install in the new home) puts back the home, the
  // scripts' variables and the description, in the record too, and resumes the previous conversation.
  const failOrigin=join(dirname(env.XDG_STATE_HOME!),"account-fail",".claude");
  for(const n of ["4","2"]) mkdirSync(failOrigin+n,{recursive:true});
  const failed=launch("account-fail",["-4","--descr",descr],{...scripts,CLAUDE_CONFIG_DIR:failOrigin,TEST_PLUGIN_FAIL_HOME:failOrigin+"2",TEST_RESET:"1",TEST_RESET_ACCOUNT:"2",TEST_EXIT:"0"},false);
  try {
   const done=await until(()=>failed.proc.exitCode!==null,25000);
   const all=rows(failed.file), envs=all.filter(e=>e.kind==="account-env").map(e=>e.data), identities=all.filter(e=>e.kind==="identity");
   const tuis=all.filter(e=>e.kind==="argv" && e.data[0]!=="plugin").map(e=>e.data);
   const record=(await owner.ls()).find(r=>r.name===identities[0]?.data.name);
   check("claude a failed account switch says so and resumes the previous conversation on the previous account",done && await failed.proc.exited===0
    && failed.output().includes("FAILED") && failed.output().includes("fixture refuses the plugin here") && failed.output().includes("on account 4, not a new one")
    && tuis.length===2 && envs.length===2 && tuis[1]?.[tuis[1].indexOf("--resume")+1]===envs[0]?.sessionId && envs[1]?.sessionId===envs[0]?.sessionId);
   check("claude a failed account switch puts back the home, the scripts' variables and the description",envs.length===2 && envs[1]?.home===failOrigin+"4"
    && envs[1]?.realty==="claude-4" && envs[1]?.rg==="claude-4" && identities[1]?.data.label===descr && record?.descr===descr && !existsSync(join(failOrigin+"2","projects")));
   if(!done || envs.length!==2) console.log(failed.output());
  } finally {await stop(failed);}
  // The target home removed after the reset was accepted: checked again at the switch, nothing changes.
  const goneOrigin=join(dirname(env.XDG_STATE_HOME!),"account-gone",".claude");
  for(const n of ["4","2"]) mkdirSync(goneOrigin+n,{recursive:true});
  const gone=launch("account-gone",["-4","--descr",descr],{...scripts,CLAUDE_CONFIG_DIR:goneOrigin,TEST_RESET_REMOVE:goneOrigin+"2",TEST_RESET:"1",TEST_RESET_ACCOUNT:"2",TEST_EXIT:"0"},false);
  try {
   const done=await until(()=>gone.proc.exitCode!==null,25000);
   const all=rows(gone.file), envs=all.filter(e=>e.kind==="account-env").map(e=>e.data), identities=all.filter(e=>e.kind==="identity");
   const record=(await owner.ls()).find(r=>r.name===identities[0]?.data.name);
   check("claude an account home removed after the reset was accepted is found missing at the switch and changes nothing",done && gone.output().includes("FAILED")
    && gone.output().includes(`account 2 has no home at ${goneOrigin}2`) && envs.length===2 && envs[1]?.home===goneOrigin+"4" && envs[1]?.sessionId===envs[0]?.sessionId
    && record?.descr===descr && !existsSync(goneOrigin+"2"));
   if(!done || envs.length!==2) console.log(gone.output());
  } finally {await stop(gone);}
  // The old face's reader not gone in time: the account is not changed, and the previous conversation resumes.
  const gate=join(dirname(env.XDG_STATE_HOME!),"account-held.gate");
  const held=launch("account-held",["-4","--descr",descr],{...scripts,TEST_RESET:"1",TEST_RESET_ACCOUNT:"2",TEST_RESET_GATE:gate,TEST_EXIT:"0"},false);
  const cancel=new AbortController(), readers:Promise<unknown>[]=[];
  try {
   const ready=await until(()=>rows(held.file).some(e=>e.kind==="identity"));
   const name=rows(held.file).find(e=>e.kind==="identity")?.data.name;
   if(ready && name){
    const competing=await owner.as(name);
    readers.push(competing.consume({topic:"account-held",wait:"30s"},cancel.signal).catch(()=>{}));
    await until(()=>false,300);
   }
   writeFileSync(gate,"");
   const failedOutput=await until(()=>held.output().includes("account was not changed"),20000);
   cancel.abort(); await Promise.all(readers);
   const done=await until(()=>held.proc.exitCode!==null,15000);
   const all=rows(held.file), envs=all.filter(e=>e.kind==="account-env").map(e=>e.data);
   const record=(await owner.ls()).find(r=>r.name===name);
   check("claude an account reset whose old reader stays fails closed and keeps the account, description and conversation",failedOutput && done
    && held.output().includes("FAILED") && envs.length===2 && envs[1]?.home===origin+"4" && envs[1]?.realty==="claude-4" && envs[1]?.sessionId===envs[0]?.sessionId && record?.descr===descr);
   if(!done || envs.length!==2) console.log(held.output());
  } finally {cancel.abort();await Promise.all(readers);await stop(held);}
  const old=launch("account-old",["-4"],{...scripts,TEST_RESET:"1",TEST_RESET_REFUSED:"2",TEST_RESET_ONLY_REFUSED:"1",TEST_RESET_NO_CAPABILITY:"1",TEST_EXIT:"0"},false);
  try {
   const done=await until(()=>old.proc.exitCode!==null,15000);
   const all=rows(old.file), answer=all.find(e=>e.kind==="reset-refused")?.data;
   check("claude a face beside a launcher that cannot switch refuses the account and stops nothing",done && !!answer?.isError
    && String(answer?.content?.[0]?.text).includes("cannot move a session to another account") && all.filter(e=>e.kind==="identity").length===1);
  } finally {await stop(old);}
 };
 const runtime = env.TEST_RUNTIME!;
 const rows = rowsIn;
 const until = async (f:()=>boolean, ms=12000) => { const end=Date.now()+ms; while(!f() && Date.now()<end) await Bun.sleep(20); return f(); };
 const launch = (suffix:string, flags:string[], extra:NodeJS.ProcessEnv={}, prompt=true) => {
  const file=env.TEST_EVENTS+"-restart-"+suffix;
  const state=env.XDG_STATE_HOME+"-restart-"+suffix;
  const proc=Bun.spawn([launcher,...flags,...(prompt ? ["restart prompt"] : [])],{cwd,env:{...env,XDG_STATE_HOME:state,TEST_EVENTS:file,TEST_RESTART_CHECK:"1",TEST_HOLD:"",AGENT_BUS_NAME:`#${runtime}/restart-${process.pid}-${suffix}@srv1`,...extra},stdout:"pipe",stderr:"pipe"});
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
 // The end of a launcher that must not start its session again. A check that fails says which of its conditions did.
 const ends=async(r:ReturnType<typeof launch>,name:string,ms:number,code:(c:number)=>boolean,kind:string)=>{
  const from=Date.now(), done=await until(()=>r.proc.exitCode!==null,ms), took=Date.now()-from;
  const seen=rows(r.file), starts=seen.filter(e=>e.kind===kind).length, again=r.output().includes("restarting in"), exit=r.proc.exitCode;
  const ok=done && code(exit!) && starts===1 && !again;
  check(`${runtime} ${name}`,ok);
  if(!ok) console.log(`${done ? `ended after ${took} ms` : `not ended after ${took} ms, the limit`}; exit code ${exit}; ${starts} ${kind}, want 1; ${again ? "says" : "does not say"} that it restarts\n`
   +`events: ${seen.map(e=>`${e.kind}+${e.at-from}`).join(" ")}\n${r.output()}`);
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
  await ends(clean,"clean exit never restarts",20000,c=>c===0,"identity");
 } finally {await stop(clean);}
 if(runtime!=="claude") {
  const server=launch("server",["--restart=1"],{TEST_KILL_SERVER:"1"});
  try {
   await ends(server,"background server exit ends without restart",20000,c=>c!==0,"server-ready");
  } finally {await stop(server);}
 }

 // ab_reset: the session's own call, through the real face, starts a new
 // conversation under the same name, without --restart and without its prompt.
 // Claude's reset runs in an account home of its own: the transcripts it writes must not become another check's newest.
 const resetHome=join(dirname(env.XDG_STATE_HOME!),`${runtime}-reset-home`);
 // Codex and OpenCode refuse an account before anything stops: the face, and the launcher asked directly.
 const resetEnv={TEST_RESET:"1",TEST_EXIT:"0",...(runtime==="claude" ? {CLAUDE_CONFIG_DIR:resetHome} : {TEST_RESET_REFUSED:"2",TEST_RESET_RAW:"1"})};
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
  if(runtime!=="claude") {
   const refused=all.find(e=>e.kind==="reset-refused")?.data, raw=all.find(e=>e.kind==="reset-raw")?.data;
   check(`${runtime} ab_reset refuses an account, in the face and in the launcher, and still resets once`,!!refused?.isError && String(refused?.content?.[0]?.text).includes("only ab-claude does")
    && raw?.status===409 && String(raw?.text).includes("applies to ab-claude only") && String(raw?.text).includes("nothing was reset") && identities.length===2);
  }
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
 // Without the bus a reset is refused and the conversation goes on; once it is back, a reset works (J292).
 for(const how of ["gone","silent"] as const) {
  const path=join(dirname(env.XDG_STATE_HOME!),`${runtime[0]}-${how}.s`), gate=join(dirname(env.XDG_STATE_HOME!),`${runtime}-${how}.gate`), bus=await busOf(path);
  const away=launch("reset-"+how,[],{AGENT_BUS_ADDR:path,TEST_RESET:"1",TEST_RESET_AWAY:gate,TEST_EXIT:"0",...(runtime==="claude" ? {CLAUDE_CONFIG_DIR:`${resetHome}-${how}`} : {})});
  try {
   const tuis=()=>rows(away.file).filter(e=>e.kind==="argv" && !["serve","app-server","plugin"].includes(e.data[0]));
   const ready=await until(()=>rows(away.file).some(e=>e.kind==="before-away"),20000);
   await bus.away(how); writeFileSync(gate,"");
   await until(()=>rows(away.file).some(e=>e.kind==="reset-away") || away.proc.exitCode!==null,14000);
   await until(()=>away.proc.exitCode!==null || tuis().length>1,1500); // longer than the grace second
   const said=rows(away.file).find(e=>e.kind==="reset-away")?.data, text=String(said?.answer?.content?.[0]?.text ?? "");
   check(`${runtime} ab_reset with the bus ${how} is refused in time and says so`,ready && !!said?.answer?.isError && said.ms<6000
    && /^not reset: the bus cannot be used now \(.+\), and a new conversation would have no bus tools; nothing was reset, try again once it is back$/.test(text) && (how==="gone" || text.includes("(no answer within 3s)")));
   check(`${runtime} ab_reset with the bus ${how} leaves the conversation running`,away.proc.exitCode===null && tuis().length===1 && !away.output().includes("resetting "));
   if(!text.includes("nothing was reset")) console.log(JSON.stringify(said),away.output());
   await bus.back(); writeFileSync(gate+".back","");
   const done=await until(()=>away.proc.exitCode!==null,25000), identities=rows(away.file).filter(e=>e.kind==="identity");
   const after=done && tuis().length===2 && identities.length===2 && identities[0]!.data.name===identities[1]!.data.name;
   check(`${runtime} a reset works again once the bus is back`,after && await away.proc.exited===0);
   if(!after) console.log(away.output());
  } finally {await stop(away);await bus.close();}
 }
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
  await accountChecks();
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
