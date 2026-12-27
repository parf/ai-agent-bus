import { test, expect, beforeEach, afterEach } from 'bun:test';
import { spawn, spawnSync, type ChildProcessWithoutNullStreams } from 'node:child_process';
import { mkdtempSync, rmSync, readFileSync } from 'node:fs';
import { resolve, join } from 'node:path';
import { createServer } from 'node:http';
import { createServer as createTLS } from 'node:https';
import { X509Certificate, createHash } from 'node:crypto';
import { inspect } from 'node:util';
const library = await import(resolve(process.env.AB_TYPESCRIPT_CLIENT_PATH ?? join(import.meta.dir,'..'),'src/index.ts')) as typeof import('../src/index.js');
const {Bus,UnexpectedAnswer,BusError,BusClosed,IdentityMismatch,ReaderInUse,UncertainOutcome,BusUnreachable,DrainTimeout,KVNotFound} = library;
const root = resolve(import.meta.dir,'../../../..');
const fixture = process.env.AB_CLIENT_FIXTURE ?? join(root,'tmp/client-fixture');
const sleep = (ms:number) => new Promise<void>(resolve => setTimeout(resolve,ms));
function barrier() { let resolve!:()=>void; const promise=new Promise<void>(r=>resolve=r); return {promise,resolve}; }
async function bounded(promise:Promise<void>,label:string) {
 let timer:ReturnType<typeof setTimeout>;
 try { await Promise.race([promise,new Promise<never>((_,reject)=>{timer=setTimeout(()=>reject(new Error(`timed out: ${label}`)),2000);})]); }
 finally {clearTimeout(timer!);}
}
// Observe the real automatic reply completing, including its response read,
// before teardown can close the bus. The implementation still does the work.
function replyCompleted(b:InstanceType<typeof Bus>) {
 const done=barrier(),reply=b.reply.bind(b);
 b.reply=async(...args:Parameters<typeof reply>)=>{const id=await reply(...args);done.resolve();return id;};
 return ()=>bounded(done.promise,'automatic reply completion');
}
let scratch:string, processFixture:ChildProcessWithoutNullStreams, info:{addr:string;tokens:{[key:string]:string}}, buses:InstanceType<typeof Bus>[], serving:Promise<void>[];
let servers:Array<ReturnType<typeof createServer>>;
const bus = (name:string) => { const b = Bus.connect({addr:info.addr,token:info.tokens[name],expectName:name,timeout:2000}); buses.push(b); return b; };
beforeEach(async () => {
  scratch = mkdtempSync(join(root,'tmp/ts-client-')); buses=[]; serving=[]; servers=[];
  processFixture = spawn(fixture,[join(scratch,'owner.sock')],{stdio:'pipe'});
  info = await new Promise((resolve,reject) => { let text=''; const timer=setTimeout(()=>reject(new Error('fixture startup timed out')),3000); processFixture.stdout.on('data',chunk=>{text+=chunk; if(text.includes('\n')) {clearTimeout(timer);resolve(JSON.parse(text.split('\n')[0]!));}}); processFixture.on('error',reject); });
});
afterEach(async () => {
  for(const b of buses) { try {b.stop();} catch {} }
  await Promise.allSettled(serving); await Promise.all(buses.map(b=>b.close()));
  for(const server of servers) { server.closeAllConnections(); await new Promise<void>(resolve=>server.close(()=>resolve())); }
  processFixture.stdin.end(); await new Promise<void>(resolve=>processFixture.once('exit',()=>resolve())); rmSync(scratch,{recursive:true,force:true});
});
async function serve(b:InstanceType<typeof Bus>,handler:(m:InstanceType<typeof library.Message>)=>string|null|Promise<string|null>,options:Parameters<InstanceType<typeof Bus>['serve']>[1]={}) {
  const promise=b.serve(handler,{drainTimeout:1000,...options}); serving.push(promise); promise.catch(()=>{}); return {promise};
}
async function fake(handler:import('node:http').RequestListener) { const server=createServer((req,res)=>{if(req.url==='/identity'){res.end('{"protocol":1,"protocol_min":1}');return;}handler(req,res);});servers.push(server);await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve)); return `http://127.0.0.1:${(server.address() as import('node:net').AddressInfo).port}`; }

// SN1, the clients' shared case: the daemon decides whether the expected name
// is the caller's own record. #worker and #worker@fixture are one record; #twin
// and #twin@fixture are two, registered before the realm paired them; another
// realm, another agent and a user's realm spelling never match.
test('SN1 an expected name matches only the record the daemon resolves it to',async()=>{
 const as=(name:string,expectName:string)=>{const b=Bus.connect({addr:info.addr,token:info.tokens[name],expectName,timeout:2000});buses.push(b);return b;};
 await expect(as('#worker@fixture','#worker').whoami()).resolves.toMatchObject({you:'#worker@fixture'});
 await expect(as('#worker@fixture','#WORKER@Fixture').whoami()).resolves.toMatchObject({you:'#worker@fixture'});
 for (const [name,expectName] of [['#twin@fixture','#twin'],['#twin','#twin@fixture'],['#worker@fixture','#worker@other'],['#worker@fixture','#caller'],['owner@fixture','owner']] as const)
  await expect(as(name,expectName).whoami(),`${name} as ${expectName}`).rejects.toBeInstanceOf(IdentityMismatch);
});

test('identity is verified before a write; roles are immutable metadata and receipts cannot loop',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture'),owner=bus('owner@fixture');
 const wrong=Bus.connect({addr:info.addr,token:info.tokens['#caller@fixture'],expectName:'#worker@fixture'});buses.push(wrong);
 await expect(wrong.send('#worker@fixture','bad')).rejects.toBeInstanceOf(IdentityMismatch);
 expect(await worker.consume({wait:0})).toBeNull();
 await expect(owner.send('#worker@fixture','bad',{roles:['owner']} as any)).rejects.toThrow('unsupported');
 const id=await owner.send('#worker@fixture','hi',{topic:'t',tag:'g'});const msg=(await worker.consume({wait:0}))!;
 expect(msg.message_id).toBe(id);expect(msg.roles).toEqual(['owner']);expect(Object.isFrozen(msg.envelope)).toBe(true);
 expect(()=>{(msg.roles as string[]).push('evil');}).toThrow(); await msg.ack();const ack=(await owner.consume({wait:0}))!;
 expect([ack.receipt,ack.re,ack.topic,ack.tag]).toEqual(['ack',id,'t','g']);await expect(ack.ack()).rejects.toThrow('non-receipt');
 expect((await caller.whoami()).you).toBe('#caller@fixture');expect((await owner.identity()).version).toBeTruthy();
});
test('an asks-only read takes the ask, leaves ordinary messages queued and waits beside the unfiltered reader',async()=>{
 const owner=bus('owner@fixture'),worker=bus('#worker@fixture');
 const ordinary=await owner.send('#worker@fixture','work');
 const ask=await owner.send('#worker@fixture','',{ask:'status'});
 const got=(await worker.consume({wait:0,asks:'only'}))!;
 expect(got.message_id).toBe(ask);expect(got.envelope.ask).toBe('status');
 expect(await worker.consume({wait:0,asks:'only'})).toBeNull();
 expect((await worker.consume({wait:0}))?.message_id).toBe(ordinary);
 // Beside a waiting unfiltered reader a second, asks-only read is not refused as a second reader.
 const reader=bus('#worker@fixture'),asker=bus('#worker@fixture');
 const waiting=reader.consume({wait:'2s'});await sleep(50);
 expect(await asker.consume({wait:0,asks:'only'})).toBeNull();
 await owner.send('#worker@fixture','later');expect((await waiting)?.body).toBe('later');
});
test('sendResult reports readers and send still returns the message ID',async()=>{
 const owner=bus('owner@fixture'),worker=bus('#worker@fixture');
 const accepted=await owner.sendResult('#worker@fixture','first');
 expect(accepted).toEqual({message_id:expect.any(String),readers:0});
 expect((await worker.consume({wait:0}))?.message_id).toBe(accepted.message_id);
 const id=await owner.send('#worker@fixture','second');
 expect(typeof id).toBe('string');
 expect((await worker.consume({wait:0}))?.message_id).toBe(id);
});
test('a zero wait is a send without one',async()=>{
 const owner=bus('owner@fixture'),worker=bus('#worker@fixture');
 for(const wait of [0,'0s','0','0ms']) {
  await expect(owner.send('#worker@fixture','zero',{wait})).resolves.toEqual(expect.any(String));
  expect((await worker.consume({wait:0}))?.body).toBe('zero');
 }
 expect(await worker.consume({wait:0})).toBeNull();
});
test('private values obey authority and absence, secrets stay redacted, closed handles refuse reads',async()=>{
 const worker=bus('#worker@fixture'),caller=bus('#caller@fixture'); const rec=worker.record('#worker@fixture');
 expect(await rec.config()).toEqual({workers:1,label:'fixture'}); const secret=await rec.secret();expect(new TextDecoder().decode(secret.reveal())).toContain('dummy-fixture');
 expect(String(secret)).toBe('Secret[redacted]');expect(inspect(secret)).not.toContain('dummy');expect(JSON.stringify(secret)).not.toContain('dummy');
 const bytes=secret.reveal();bytes.fill(0);expect(new TextDecoder().decode(secret.reveal())).toContain('dummy');
 await expect(caller.record('#worker@fixture').config()).rejects.toMatchObject({status:403});expect(await caller.record('#caller@fixture').config()).toBeNull();await expect(caller.record('#caller@fixture').secret()).rejects.toMatchObject({status:404});
 await worker.close();await expect(rec.config()).rejects.toBeInstanceOf(BusClosed);expect(()=>worker.record('jobs@fixture')).toThrow(BusClosed);
});
test('KV preserves signed int64, binary strings, modes and atomic JSON operations',async()=>{
 const owner=bus('owner@fixture'),kv=owner.record('jobs@fixture').kv;
 await kv.set('int','big',9223372036854775806n,{mode:'set'});await expect(kv.get('int','big')).resolves.toEqual({kind:'int',value:9223372036854775806n});expect(await kv.increment('big')).toBe(9223372036854775807n);
 await expect(kv.increment('big')).rejects.toBeInstanceOf(BusError);await expect(kv.set('int','oops',9223372036854775808n,{mode:'set'})).rejects.toThrow('int64');
 await kv.set('string','bytes',new Uint8Array([0,255,1]),{mode:'set'});expect((await kv.get('string','bytes')).value).toEqual(new Uint8Array([0,255,1]));
 await kv.set('string','empty',new Uint8Array(),{mode:'set'});expect((await kv.get('string','empty')).value).toBe('');
 await expect(kv.set('string','empty','x',{mode:'add'})).rejects.toBeInstanceOf(BusError);await expect(kv.set('string','missing','x',{mode:'replace'})).rejects.toBeInstanceOf(BusError);
 await kv.set('json','state',{done:1,items:[]},{mode:'set'});await kv.jsonApply('state',[{op:'inc',key:'done',value:1},{op:'push',key:'items',value:'widget'}]);
 expect((await kv.get('json','state')).value).toEqual({done:2,items:['widget']});
 await expect(kv.jsonApply('state',[{op:'inc',key:'done',value:1},{op:'bad',key:'items'}])).rejects.toBeInstanceOf(BusError);expect((await kv.get('json','state')).value).toEqual({done:2,items:['widget']});
 expect((await kv.list()).int.map((item:{name:string})=>item.name)).toContain('big');expect(await kv.delete('int','big')).toBe(true);await expect(kv.get('int','big')).rejects.toBeInstanceOf(KVNotFound);
});
test('registry target handles and lock authority, waiting, force release and cancellation',async()=>{
 const owner=bus('owner@fixture'),worker=bus('#worker@fixture');await owner.register({name:'test@fixture',kind:'queue',allow:['*']});const rec=owner.record('test@fixture');expect((await rec.lookup()).name).toBe('test@fixture');
 await rec.manage({maintainers:['#worker@fixture']});await rec.locks.acquire('build',{ttl:'1s'});expect((await rec.locks.holders())[0]).toMatchObject({name:'build',holder:'owner@fixture'});
 await expect(rec.locks.tryAcquire('build',{ttl:'1s'})).rejects.toMatchObject({status:409});expect(await worker.record('test@fixture').locks.forceRelease('build')).toBe('owner@fixture');
 await rec.locks.acquire('build',{ttl:'1s'});const take=worker.record('test@fixture').locks.acquire('build',{ttl:'1s',wait:'1s'});await rec.locks.release('build');await take;await worker.record('test@fixture').locks.extend('build','2s');
 await worker.record('test@fixture').locks.release('build');await rec.locks.acquire('build',{ttl:'100ms'});const requested=barrier();
 const addr=await fake((req,res)=>{if(req.url==='/status')res.end('{"you":"#worker@fixture"}');else if(req.url?.startsWith('/lock'))requested.resolve();});
 const held=Bus.connect({addr,timeout:1000});buses.push(held);
 const controller=new AbortController();const abort=held.record('test@fixture').locks.acquire('build',{ttl:'100ms',wait:'1s',signal:controller.signal});await bounded(requested.promise,'held lock request');controller.abort();await expect(abort).rejects.toMatchObject({name:'AbortError'});await sleep(110);/* Real lease expiry, not asynchronous completion. */expect(await rec.locks.holders()).toEqual([]);await rec.unregister();await expect(rec.lookup()).rejects.toMatchObject({status:404});
});
test('parallel calls, capacity-bound nested calls and alternate reply inbox',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture'),helper=bus('#helper@fixture');let active=0,max=0;
 await serve(helper,async msg=>`helper:${msg.body}`);
 await serve(worker,async msg=>{active++;max=Math.max(max,active);try{expect(await worker.record('#worker@fixture').config()).toMatchObject({workers:1}); const result=await worker.call('#helper@fixture',msg.body,{timeout:1000});expect(result.kind).toBe('answer');return result.kind==='answer'?result.message.body:'';}finally{active--;}},{workers:1});
 const results=await Promise.all([1,2,3,4].map(n=>caller.call('#worker@fixture',String(n),{timeout:2500})));expect(results.map(r=>r.kind==='answer'?r.message.body:r.kind)).toEqual(['helper:1','helper:2','helper:3','helper:4']);expect(max).toBe(1);
 const outcome=await caller.call('#worker@fixture','alternate',{timeout:1500,reply_to:{name:'jobs@fixture',topic:'alternate'}});expect(outcome.kind).toBe('answer');if(outcome.kind==='answer')expect(outcome.message.body).toBe('helper:alternate');
 await expect(worker.consume({wait:0})).rejects.toBeInstanceOf(ReaderInUse);
});
test('empty answer differs from done, manual answer stays single, exceptions produce ack only',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture');let errors=0;
 await serve(worker,async msg=>{if(msg.body==='done')return null;if(msg.body==='fail')throw new Error('SECRET-do-not-log');if(msg.body==='manual'){await msg.reply('manual');return 'duplicate';}return '';},{onError:(_id,type)=>{expect(type).toBe('Error');errors++;}});
 expect((await caller.call('#worker@fixture','empty',{timeout:500})).kind).toBe('answer');expect((await caller.call('#worker@fixture','done',{timeout:500})).kind).toBe('done');const manual=await caller.call('#worker@fixture','manual',{timeout:500});expect(manual.kind==='answer'&&manual.message.body).toBe('manual');
 // The budget is only the window in which no answer may come: what is proved is the ack and the error, so it is wide enough for a loaded host (J114).
 let acks=0;const result=await caller.call('#worker@fixture','fail',{timeout:1000,onAck:()=>{acks++;}});expect(result).toEqual({kind:'timeout',acked:true});expect(acks).toBe(1);expect(errors).toBe(1);await expect(caller.consume({wait:0})).resolves.toBeNull();
});
// The answer goes to the sender, or to the reply-to when there is one: that agent's Allow counts.
for (const [what,returned,redirected] of [['answer','text',false],['done',null,false],['answer','text',true]] as const) test(`a refused ack and ${what} are told and the handler runs once${redirected?', with a reply-to':''}`,async()=>{
 const owner=bus('owner@fixture'),outsider=bus('#outsider@fixture'),caller=bus('#caller@fixture'),worker=bus('#worker@fixture');
 await owner.request('POST','/manage',{name:'#outsider@fixture',allow:['#caller@fixture']});
 const handled:string[]=[],told:unknown[]=[];
 const quiet=await (redirected?caller.send('#worker@fixture','quiet',{reply_to:{name:'#outsider@fixture'}}):outsider.send('#worker@fixture','quiet'));
 await serve(worker,msg=>{handled.push(msg.body);return returned;},{onError:(...args)=>told.push(args)});
 const next=await caller.call('#worker@fixture','next',{timeout:2000});
 expect(next.kind).toBe(what);expect(handled).toEqual(['quiet','next']);
 expect(told).toEqual(['ack',what].map(w=>[quiet,'BusError',`could not send the ${w}: refused; to allow it, add #worker@fixture to the Allow of #outsider@fixture`]));
});
test('an ack that breaks is told by its type and the handler runs once',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture'),handled:string[]=[],lines:unknown[][]=[],said=console.error;let broken:Error;
 worker.ack=async()=>{throw broken;};console.error=(...args)=>{lines.push(args);};
 try{
  await serve(worker,msg=>{handled.push(msg.body);return 'ok';});
  for(broken of [new UncertainOutcome('private words'),new BusError(503,'private words','unavailable'),new BusError(403,'private words','other')]){
   handled.length=lines.length=0;
   const outcome=await caller.call('#worker@fixture','work',{timeout:2000});
   expect(outcome.kind).toBe('answer');expect(handled).toEqual(['work']);
   expect(lines).toEqual([[expect.stringMatching(new RegExp(`^agent-bus could not send the ack: ${broken.name} \\(message [0-9a-f]+\\)$`))]]);
  }
 }finally{console.error=said;}
});
test('a deadline that passes during the ack does not stop the handler',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture'),ran=barrier(),ack=worker.ack.bind(worker);
 worker.ack=async message=>{await sleep(Math.max(0,Date.parse(message.deadline as string)-Date.now())+20);return ack(message);};
 await caller.send('#worker@fixture','late ack',{wait:'400ms'});
 await serve(worker,()=>{ran.resolve();return null;});
 await bounded(ran.promise,'the handler');
});
test('no prefetch at capacity; stopping drains the taken message and pending handler call',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture'),helper=bus('#helper@fixture');let entered!:()=>void,release!:()=>void;const began=new Promise<void>(r=>entered=r),gate=new Promise<void>(r=>release=r);let count=0;
 await serve(helper,async()=>{await gate;return 'nested';});const running=await serve(worker,async msg=>{count++;entered();const result=await worker.call('#helper@fixture',msg.body,{timeout:700});return result.kind==='answer'?result.message.body:null;},{workers:1});
 const first=caller.call('#worker@fixture','one',{timeout:1000});await began;const second=await caller.send('#worker@fixture','two');await sleep(70); // Deliberate observation window: no prefetch while capacity stays full.
 worker.stop();release();expect((await first).kind).toBe('answer');await running.promise;expect(count).toBe(1);expect((await worker.consume({wait:0}))?.message_id).toBe(second);
});
test('drain is bounded and abort cancels a call without retry',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture'),helper=bus('#helper@fixture');const replied=replyCompleted(worker);let release!:()=>void;const gate=new Promise<void>(r=>release=r);let entered!:()=>void;const began=new Promise<void>(r=>entered=r);
 const running=await serve(worker,async()=>{entered();await gate;return 'late';},{drainTimeout:30});await caller.send('#worker@fixture','hang');await began;worker.stop();await expect(running.promise).rejects.toBeInstanceOf(DrainTimeout);release();await replied();
 const controller=new AbortController();const call=caller.call('#helper@fixture','cancel',{timeout:1000,signal:controller.signal});expect(await helper.consume({wait:1000})).not.toBeNull();controller.abort();await expect(call).rejects.toMatchObject({name:'AbortError'});await expect(caller.consume({wait:0,topic:'unused'})).resolves.toBeNull();
});
test('wrong and absent receipt re cannot finish a call; late replies are not served as work',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture');let handled=0;const reached=barrier();const servingCaller=await serve(caller,msg=>{if(msg.body==='ordering-barrier')reached.resolve();else handled++;return null;});
 // Complete an observed call before late duplicates; a cold deadline does not prove a send.
 const call=caller.call('#worker@fixture','x',{timeout:2000});const msg=await worker.consume({wait:1000});expect(msg).not.toBeNull();if(!msg)throw new Error('call request missing');
 await worker.request('POST','/send',{to:msg.from,topic:msg.topic,tag:msg.tag,receipt:'done',re:'wrong'});await worker.request('POST','/send',{to:msg.from,topic:msg.topic,tag:msg.tag,receipt:'done'});
 await worker.reply(msg,'real answer');const result=await call;expect(result.kind).toBe('answer');if(result.kind==='answer')expect(result.message.re).toBe(msg.message_id);if(result.kind==='answer')expect(result.message.body).toBe('real answer');await worker.request('POST','/send',{to:msg.from,topic:msg.topic,tag:msg.tag,body:'late',re:msg.message_id});await worker.request('POST','/send',{to:msg.from,topic:msg.topic,tag:msg.tag,body:'route-correlated-late'});await worker.send('#caller@fixture','ordering-barrier');await bounded(reached.promise,'inbox ordering barrier');caller.stop();await servingCaller.promise;expect(handled).toBe(0);
});
test('Unix account identity and token override reach the real daemon',async()=>{
 const owner=Bus.connect({addr:join(scratch,'owner.sock'),token:'',expectName:'owner@fixture'}),worker=Bus.connect({addr:join(scratch,'owner.sock'),token:info.tokens['#worker@fixture'],expectName:'#worker@fixture'});buses.push(owner,worker);
 expect((await owner.whoami()).you).toBe('owner@fixture');expect((await worker.whoami()).you).toBe('#worker@fixture');await owner.send('#worker@fixture','unix');expect((await worker.consume({wait:0}))?.body).toBe('unix');
});
test('uncertain POST and destructive consume are surfaced, never replayed, budgets include send',async()=>{
 let posts=0,consumes=0;
 const addr=await fake((req,res)=>{if(req.url==='/status'){res.end('{"you":"#caller@fixture"}');return;}if(req.url==='/send'){posts++;req.socket.destroy();return;}if(req.url?.startsWith('/consume')){consumes++;req.socket.destroy();}});
 const b=Bus.connect({addr,token:'dummy',timeout:500});buses.push(b);await expect(b.send('#worker','x')).rejects.toBeInstanceOf(UncertainOutcome);expect(posts).toBe(1);await expect(b.consume({wait:0})).rejects.toBeInstanceOf(UncertainOutcome);expect(consumes).toBe(1);
 // Hold the POST open until the client ends it. A delayed success races the
 // timeout when a loaded event loop resumes with both timers overdue.
 const held=await fake((req,res)=>{if(req.url==='/status')res.end('{"you":"#caller@fixture"}');});
 const c=Bus.connect({addr:held,timeout:1000});buses.push(c);
 await c.whoami(); // This check exercises the send budget, not identity discovery.
 const started=performance.now();
 await expect(c.call('#worker','x',{timeout:50})).rejects.toBeInstanceOf(UncertainOutcome);
 expect(performance.now()-started).toBeLessThan(500);
 // An uncertain write does not promise the server received it by the deadline.
 // The dropped-connection checks above prove that writes are not replayed.
});
test('certificate pins are verified before any credentials; correct pin permits HTTPS',async()=>{
 const key=join(scratch,'key.pem'),cert=join(scratch,'cert.pem');const created=spawnSync('openssl',['req','-x509','-newkey','rsa:2048','-nodes','-days','1','-subj','/CN=localhost','-keyout',key,'-out',cert],{stdio:'ignore'});expect(created.status).toBe(0);
 let credentials=0;const server=createTLS({key:readFileSync(key),cert:readFileSync(cert)},(req,res)=>{if(req.headers['x-agent-bus-token'])credentials++;res.end('{"you":"#caller@fixture","protocol":1,"protocol_min":1}');});servers.push(server);await new Promise<void>(r=>server.listen(0,'127.0.0.1',r));const addr=`https://127.0.0.1:${(server.address() as import('node:net').AddressInfo).port}`;
 const wrong=Bus.connect({addr,token:'must-not-leak',fingerprint:'00'.repeat(32)});buses.push(wrong);await expect(wrong.whoami()).rejects.toBeInstanceOf(BusUnreachable);expect(credentials).toBe(0);
 const pin=createHash('sha256').update(new X509Certificate(readFileSync(cert)).raw).digest('hex');const right=Bus.connect({addr,token:'dummy',fingerprint:pin});buses.push(right);expect((await right.whoami()).you).toBe('#caller@fixture');expect(credentials).toBe(2);
});

test('stopping cancels the waiting serving read, which takes nothing',async()=>{
 let polled!:()=>void,closed!:()=>void;const begun=new Promise<void>(r=>polled=r),gone=new Promise<void>(r=>closed=r);let polls=0,handled=0,sends=0;
 const addr=await fake((req,res)=>{if(req.url==='/status'){res.end('{"you":"#worker@fixture"}');return;}if(req.url?.startsWith('/consume')){polls++;expect(req.url).toContain('wait=25000ms');polled();res.on('close',()=>closed());return;}sends++;res.end('{"message_id":"x"}');});
 const b=Bus.connect({addr,timeout:1000});buses.push(b);const running=await serve(b,()=>{handled++;return 'answer';},{drainTimeout:1000});await begun;const stopped=performance.now();b.stop();
 await bounded(gone,'serving read cancelled');await running.promise;expect(performance.now()-stopped).toBeLessThan(500);expect(polls).toBe(1);expect(handled).toBe(0);expect(sends).toBe(0);
});

test('a pending call holds one long read instead of polling',async()=>{
 let consumes=0,sent!:()=>void;const sending=new Promise<void>(r=>sent=r);const waits:string[]=[];
 const addr=await fake((req,res)=>{if(req.url==='/status'){res.end('{"you":"#caller@fixture"}');return;}if(req.url==='/send'){sent();res.end('{"message_id":"m1"}');return;}if(req.url?.startsWith('/consume')){consumes++;waits.push(new URL(req.url,'http://x').searchParams.get('wait')!);return;}res.end('{}');});
 const b=Bus.connect({addr,timeout:1000});buses.push(b);const call=b.call('#worker@fixture','x',{timeout:1500});await sending;await sleep(600);
 expect(consumes).toBe(1);expect(Number(waits[0]!.replace('ms',''))).toBeGreaterThan(800);
 await expect(call).resolves.toEqual({kind:'timeout',acked:false});
});

test('call identity timeout is a timeout outcome, and closing wakes a pending call',async()=>{
 let sends=0;const addr=await fake((req,res)=>{if(req.url==='/status')return;else {sends++;res.end('{"message_id":"no"}');}});const b=Bus.connect({addr,timeout:500});buses.push(b);await expect(b.call('#worker','x',{timeout:25})).resolves.toEqual({kind:'timeout',acked:false});expect(sends).toBe(0);
 const caller=bus('#caller@fixture'),helper=bus('#helper@fixture');const waiting=caller.call('#helper@fixture','close',{timeout:1000});expect(await helper.consume({wait:1000})).not.toBeNull();await caller.close();await expect(waiting).rejects.toBeInstanceOf(BusClosed);
});

test('KV string bytes preserve a leading UTF8 BOM exactly',async()=>{
 const kv=bus('owner@fixture').record('jobs@fixture').kv;
 const original=new Uint8Array([239,187,191,65]);
 await kv.set('string','bom',original,{mode:'set'});
 const stored=await kv.get('string','bom');
 expect(stored.kind).toBe('string');
 const bytes=typeof stored.value==='string'?new TextEncoder().encode(stored.value):stored.value;
 expect(bytes).toEqual(original);
});

test('serve skips an expired caller deadline before ack and handler, and accepts an unset deadline',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture');
 const expired=await caller.send('#worker@fixture','expired',{wait:'1ms',topic:'deadlines'});
 await sleep(15); // Intentionally cross the message deadline before starting service.
 const seen:string[]=[];let finish!:()=>void;const received=new Promise<void>(r=>finish=r);
 const running=await serve(worker,msg=>{seen.push(msg.body);finish();return 'answer';});
 await caller.send('#worker@fixture','unset',{topic:'deadlines'});
 await received;worker.stop();await running.promise;
 expect(seen).toEqual(['unset']);
 const responses:InstanceType<typeof library.Message>[]=[];for(let message; (message=await caller.consume({wait:0}));)responses.push(message);
 expect(responses.some(message=>message.re===expired)).toBe(false);
 expect(responses.filter(message=>message.receipt==='ack')).toHaveLength(1);
});
test('serve topic filtering leaves unrelated requests in the daemon inbox',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture');
 const unrelated=await caller.send('#worker@fixture','other',{topic:'other'});
 const seen:string[]=[];let finish!:()=>void;const received=new Promise<void>(r=>finish=r);
 const running=await serve(worker,msg=>{seen.push(msg.body);finish();return 'answer';},{topic:'selected'});
 await caller.send('#worker@fixture','selected',{topic:'selected'});
 await received;worker.stop();await running.promise;
 expect(seen).toEqual(['selected']);
 expect((await worker.consume({wait:0}))?.message_id).toBe(unrelated);
});
test('an alternate reply inbox carries the call topic, which a replier would otherwise read as none',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture');
 const pending=caller.call('#worker@fixture','q',{timeout:2000,topic:'build',reply_to:{name:'jobs@fixture'}});
 const request=await worker.consume({wait:1000});expect(request?.reply_to?.topic).toBe('build');
 const route=request!.reply_to!;await worker.send(route.name!,'a',{topic:route.topic ?? '',tag:route.tag!});
 const outcome=await pending;expect(outcome.kind==='answer'&&[outcome.message.body,outcome.message.topic]).toEqual(['a','build']);
});
test('a consume or lock wait is added to the request budget, so an empty inbox is not an uncertain outcome',async()=>{
 const short=(name:string)=>{const b=Bus.connect({addr:info.addr,token:info.tokens[name],expectName:name,timeout:500});buses.push(b);return b;};
 const owner=bus('owner@fixture'),reader=short('owner@fixture'),waiter=short('#worker@fixture');
 const started=performance.now();expect(await reader.consume({wait:1000})).toBeNull();expect(performance.now()-started).toBeGreaterThanOrEqual(900);
 await owner.register({name:'budget@fixture',kind:'queue',allow:['*']});const rec=owner.record('budget@fixture');await rec.manage({maintainers:['#worker@fixture']});
 await rec.locks.acquire('budget',{ttl:'5s'});setTimeout(()=>{rec.locks.release('budget').catch(()=>{});},800);
 await waiter.record('budget@fixture').locks.acquire('budget',{ttl:'1s',wait:'2s'});await waiter.record('budget@fixture').locks.release('budget');
});
test('an ask travels as the field, with no body, and a call can make one',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture');
 await serve(worker,async msg=>`ask=${msg.ask ?? ''} body=${msg.body}`);
 const asked=await caller.call('#worker@fixture','',{timeout:1000,ask:'help'});expect(asked.kind==='answer'&&asked.message.body).toBe('ask=help body=');
 const plain=await caller.call('#worker@fixture','work',{timeout:1000});expect(plain.kind==='answer'&&plain.message.body).toBe('ask= body=work');
 await expect(caller.send('#worker@fixture','text',{ask:'help'})).rejects.toMatchObject({status:400});
});

test('opt-in onReply receives a real reply without invoking or answering a request handler',async()=>{
 const worker=bus('#worker@fixture'),caller=bus('#caller@fixture');
 const id=await worker.send('#caller@fixture','routed',{topic:'telegram-router',tag:'fixed-route',reply_to:{name:'#worker@fixture',topic:'telegram-router',tag:'fixed-route'}});
 const request=(await caller.consume({wait:1000}))!;
 const received=barrier();let requests=0;let answer:InstanceType<typeof library.Message>|undefined;
 await serve(worker,()=>{requests++;return 'wrong handler';},{onReply:message=>{answer=message;received.resolve();}});
 await caller.reply(request,'session answer');
 await Promise.race([received.promise,sleep(2000)]);
 expect(answer?.re).toBe(id);expect(answer?.from).toBe('#caller@fixture');expect(answer?.body).toBe('session answer');expect(answer?.topic).toBe('telegram-router');expect(answer?.tag).toBe('fixed-route');
 expect(requests).toBe(0);expect(await caller.consume({wait:50})).toBeNull();
});

test('onReply never receives a late answer to this Bus\'s own call',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture');const late:string[]=[];let handled=0;const reached=barrier();
 const servingCaller=await serve(caller,msg=>{if(msg.body==='ordering-barrier')reached.resolve();else handled++;return null;},{onReply:m=>{late.push(m.body);}});
 const call=caller.call('#worker@fixture','x',{timeout:2000});const msg=await worker.consume({wait:1000});expect(msg).not.toBeNull();if(!msg)throw new Error('call request missing');
 await worker.reply(msg,'real answer');const result=await call;expect(result.kind).toBe('answer');
 await worker.request('POST','/send',{to:msg.from,topic:msg.topic,tag:msg.tag,body:'late',re:msg.message_id});
 const sent=await caller.send('#worker@fixture','question',{topic:'long',tag:'q1'});const question=(await worker.consume({wait:1000}))!;expect(question.message_id).toBe(sent);await worker.reply(question,'deferred');
 await worker.send('#caller@fixture','ordering-barrier');await bounded(reached.promise,'inbox ordering barrier');await sleep(50);caller.stop();await servingCaller.promise;
 expect(late).toEqual(['deferred']);expect(handled).toBe(0);
});

test('opt-in matchesReply selects a non-re correlation and leaves ordinary requests unchanged',async()=>{
 const worker=bus('#worker@fixture'),caller=bus('#caller@fixture');
 const received=barrier(),handled=barrier();let replies=0,requests=0;
 await serve(worker,()=>{requests++;handled.resolve();return 'request answer';},{matchesReply:async m=>m.topic==='router'&&m.tag==='fixed',onReply:m=>{replies++;expect(m.re).toBeUndefined();received.resolve();}});
 await caller.send('#worker@fixture','MCP answer',{topic:'router',tag:'fixed'});
 await Promise.race([received.promise,sleep(2000)]);expect(replies).toBe(1);expect(requests).toBe(0);
 expect(await caller.consume({wait:50})).toBeNull();
 const done=replyCompleted(worker);
 await caller.send('#worker@fixture','ordinary',{topic:'other',tag:'tag'});
 await bounded(handled.promise,'ordinary request');await done();expect(requests).toBe(1);expect(replies).toBe(1);
});

test('client bearer credentials never appear in diagnostic printing',()=>{
 const client=Bus.connect({addr:info.addr,token:'client-token-sentinel'});buses.push(client);
 for(const output of [inspect(client,{depth:10}),JSON.stringify(client),String(client)])expect(output).not.toContain('client-token-sentinel');
});

test('a stalled reply classifier does not block a pending call answer',async()=>{
 const worker=bus('#worker@fixture'),caller=bus('#caller@fixture');
 const started=barrier(),release=barrier();
 await serve(worker,()=>null,{matchesReply:async()=>{started.resolve();await release.promise;return true;},onReply:()=>{}});
 await caller.send('#worker@fixture','classify');await bounded(started.promise,'reply classifier start');
 try {
  const pending=worker.call('#caller@fixture','request',{timeout:300});
  const request=await caller.consume({wait:1000});expect(request).not.toBeNull();await caller.reply(request!,'answer');
  expect((await pending).kind).toBe('answer');
 } finally {release.resolve();}
});

test('a throwing reply classifier reports onError and leaves serving active',async()=>{
 const worker=bus('#worker@fixture'),caller=bus('#caller@fixture');const errored=barrier();let errors=0;
 await serve(worker,()=> 'healthy',{matchesReply:async message=>{if(message.body==='bad')throw TypeError('classifier failed');return false;},onReply:()=>{},onError:(_id,type)=>{expect(type).toBe('TypeError');errors++;errored.resolve();}});
 await caller.send('#worker@fixture','bad');await bounded(errored.promise,'classifier onError');
 expect(errors).toBe(1);const result=await caller.call('#worker@fixture','good',{timeout:1000});expect(result.kind).toBe('answer');
});

test('maySend asks for another name and never reads an error or a foreign answer as no',async()=>{
 const owner=bus('owner@fixture'),worker=bus('#worker@fixture');
 await owner.request('POST','/register',{name:'#closed@fixture',kind:'agent',allow:['#caller@fixture']});
 expect(await owner.maySend('#caller@fixture','#closed@fixture')).toBe(true);
 expect(await owner.maySend('#worker@fixture','#closed@fixture')).toBe(false);
 expect(await owner.maySend('#nobody@fixture','#closed@fixture')).toBe(false);
 await expect(worker.maySend('#caller@fixture','#closed@fixture')).rejects.toMatchObject({status:404});
 await expect(owner.maySend('#caller@fixture','#absent@fixture')).rejects.toMatchObject({status:404});
 await expect(owner.maySend('','#closed@fixture')).rejects.toThrow('maySend');
 expect(typeof await owner.maySend('#caller','#closed@fixture')).toBe('boolean');
 expect(await owner.maySend('#CALLER@Fixture','#closed@fixture')).toBe(true);
 const answers=['{"may_send":true}','{"may_send":true,"who":"#other@fixture"}','{"who":"#worker@fixture"}','{"may_send":"yes","who":"#worker@fixture"}','not json'];
 const addr=await fake((req,res)=>{if(req.url==='/status')res.end('{"you":"#worker@fixture"}');else res.end(answers.shift());});
 const stub=Bus.connect({addr,token:'dummy',expectName:'#worker@fixture',timeout:1000});buses.push(stub);
 for(let i=0;i<4;i++) await expect(stub.maySend('#worker@fixture','#t@fixture')).rejects.toBeInstanceOf(UnexpectedAnswer);
 await expect(stub.maySend('#worker@fixture','#t@fixture')).rejects.toBeDefined();
});

// RT8 uses the same concrete protocol examples as the other native adapters.
// The override supports a dependency branch before the shared cases land.
type SharedCase = {
 id:string;
 request:{to:string;body:string;topic?:string;tag?:string;ask?:import('../src/bus.js').SendOptions['ask']};
 answer?:string;
 expected:{[key:string]:string};
};
function conformanceCases(file:string): SharedCase[] {
 const directory=process.env.AB_CLIENT_CONFORMANCE_CASES ?? join(root,'src/testdata/client-conformance');
 const rows=JSON.parse(readFileSync(join(directory,`${file}.json`),'utf8')) as SharedCase[];
 expect(rows.length).toBeGreaterThan(0);
 return rows;
}
function expectEnvelope(message:InstanceType<typeof library.Message>,expected:SharedCase['expected']) {
 const fields:{[key:string]:unknown}={...message.envelope,from:message.from,body:message.body,topic:message.topic ?? '',tag:message.tag ?? '',ask:message.ask ?? ''};
 for(const [key,value] of Object.entries(expected)) expect(fields[key]).toBe(value);
}

test('RT8 shared send cases',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture');
 for(const row of conformanceCases('send')) {
  const {to,body,...options}=row.request;
  const sent=await caller.send(to,body,options);
  const message=await worker.consume({wait:0});
  expect(message).not.toBeNull();
  expectEnvelope(message!,row.expected);
  expect(message!.message_id).toBe(sent);
 }
});

test('RT8 shared call cases',async()=>{
 const caller=bus('#caller@fixture'),worker=bus('#worker@fixture');
 const rows=conformanceCases('call'),handled:string[]=[],ids=new Map<string,string>();
 await serve(worker,message=>{
  const row=rows.find(row=>row.request.body===message.body);
  expect(row).toBeDefined();
  handled.push(message.body);ids.set(message.body,message.message_id);
  return row!.answer!;
 });
 for(const row of rows) {
  const {to,body,...options}=row.request;
  const outcome=await caller.call(to,body,{...options,timeout:2000});
  expect(outcome.kind).toBe('answer');
  if(outcome.kind==='answer') {
   expectEnvelope(outcome.message,row.expected);
   expect(outcome.message.re).toBe(ids.get(body));
  }
 }
 expect(handled).toEqual(rows.map(row=>row.request.body));
});

test('RT21 shared self-call gets its handler answer',async()=>{
 const caller=bus('#caller@fixture');
 const rows=conformanceCases('self-call'),handled:string[]=[],ids=new Map<string,string>();
 await serve(caller,message=>{
  const row=rows.find(row=>row.request.body===message.body);
  expect(row).toBeDefined();
  handled.push(message.body);ids.set(message.body,message.message_id);
  return row!.answer!;
 });
 for(const row of rows) {
  const {to,body,...options}=row.request;
  const outcome=await caller.call(to,body,{...options,timeout:2000});
  expect(outcome.kind).toBe('answer');
  if(outcome.kind==='answer') {
   expectEnvelope(outcome.message,row.expected);
   expect(outcome.message.re).toBe(ids.get(body));
  }
 }
 expect(handled).toEqual(rows.map(row=>row.request.body));
});

function pendingCalls(b:InstanceType<typeof Bus>): Array<{request?:InstanceType<typeof library.Message>;early:unknown[]}> {
 return [...(b as any).pending.values()];
}

test('RT21 early self request before the send response is still work',async()=>{
 const caller=bus('#caller@fixture'),row=conformanceCases('self-call')[0]!;
 const original=(caller as any).request.bind(caller);
 (caller as any).request=async(method:string,path:string,body:any,options:any)=>{
  const result=await original(method,path,body,options);
  if(path==='/send'&&body?.body===row.request.body) {
   const until=performance.now()+1000;
   while(!pendingCalls(caller).some(entry=>entry.early.length)&&performance.now()<until) await sleep(5);
   expect(pendingCalls(caller).some(entry=>entry.early.length)).toBe(true);
  }
  return result;
 };
 const ids:string[]=[];
 await serve(caller,message=>{ids.push(message.message_id);return row.answer!;});
 const {to,body,...options}=row.request;
 const outcome=await caller.call(to,body,{...options,timeout:2000});
 expect(outcome.kind).toBe('answer');
 if(outcome.kind==='answer') {
  expectEnvelope(outcome.message,row.expected);
  expect(outcome.message.re).toBe(ids[0]);
 }
 expect(ids).toHaveLength(1);
});

test('RT21 self call supports an alternate reply inbox',async()=>{
 const caller=bus('#caller@fixture'),row=conformanceCases('self-call')[0]!,ids:string[]=[];
 await serve(caller,message=>{ids.push(message.message_id);return row.answer!;});
 const {to,body,...options}=row.request;
 const outcome=await caller.call(to,body,{...options,timeout:2000,reply_to:{name:'jobs@fixture',topic:'self-return'}});
 expect(outcome.kind).toBe('answer');
 if(outcome.kind==='answer') {
  expectEnvelope(outcome.message,{...row.expected,to:'jobs@fixture',topic:'self-return'});
  expect(outcome.message.re).toBe(ids[0]);
 }
 expect(ids).toHaveLength(1);
});

test('RT21 retained self work respects capacity and drains after stop',async()=>{
 const caller=bus('#caller@fixture'),owner=bus('owner@fixture'),row=conformanceCases('self-call')[0]!;
 const entered=barrier(),release=barrier(),progressed=barrier(),readRelease=barrier();
 const seen:string[]=[];
 const running=await serve(caller,async message=>{
  seen.push(message.body);
  if(message.body==='hold slot'){entered.resolve();await release.promise;return 'released';}
  return row.answer!;
 },{workers:1,drainTimeout:4000});
 await owner.send('#caller@fixture','hold slot');await bounded(entered.promise,'occupied worker');
 const original=(caller as any).read.bind(caller);
 let activeAtProgress=0,retainedAtProgress=false;
 (caller as any).read=async(options:any)=>{
  const active=(caller as any).serving?.active.size ?? 0;
  const retained=pendingCalls(caller).some(entry=>entry.request);
  if(retained||active>1){activeAtProgress=active;retainedAtProgress=retained;progressed.resolve();await readRelease.promise;}
  return original(options);
 };
 const {to,body,...options}=row.request;
 const result=caller.call(to,body,{...options,timeout:3000});result.catch(()=>{});
 try {
  await bounded(progressed.promise,'self request routed while full');
  expect(activeAtProgress).toBe(1);
  expect(retainedAtProgress).toBe(true);
  expect(seen).toEqual(['hold slot']);
  const server=(caller as any).serving;
  caller.stop();release.resolve();
  const until=performance.now()+1000;
  while(server.active.size&&performance.now()<until)await sleep(1);
  expect(server.active.size).toBe(0);
  // The call's own read is still blocked: the drain loop itself takes the
  // already-taken self request once the slot frees, before the generation ends.
  const handledBy=performance.now()+1000;
  while(seen.length<2&&performance.now()<handledBy)await sleep(1);
  expect(seen).toEqual(['hold slot',row.request.body]);
 } finally {release.resolve();readRelease.resolve();}
 const outcome=await result;
 expect(outcome.kind).toBe('answer');
 if(outcome.kind==='answer')expectEnvelope(outcome.message,row.expected);
 await running.promise;
 expect(seen).toEqual(['hold slot',row.request.body]);
});


test('bigfiles use real authority and preserve exact streamed bytes',async()=>{
 const worker=bus('#worker@fixture'),caller=bus('#caller@fixture');
 const big=worker.record('#worker@fixture').bigfile,data=Buffer.alloc(1048577,255);
 const sha256=createHash('sha256').update(data).digest('hex');
 async function* source(){yield data.subarray(0,123);yield data.subarray(123);}
 const info=await big.put('mail/raw',source(),{size:data.length,ttl:'30d',sha256});
 expect(info.size).toBe(data.length);expect(info.sha256).toBe(sha256);expect(info.replaced).toBe(false);
 const downloaded=await caller.record('#worker@fixture').bigfile.get('mail/raw');
 expect(downloaded.data).toEqual(data);expect(downloaded.info.sha256).toBe(sha256);
 await expect(caller.record('#worker@fixture').bigfile.put('mail/raw',Buffer.from('forbidden'))).rejects.toMatchObject({status:403});
 expect((await big.put('mail/raw',data)).replaced).toBe(true);
 expect((await big.list()).map(k=>k.name)).toEqual(['mail/raw']);
 expect(await big.delete('mail/raw')).toBe(true);expect(await big.delete('mail/raw')).toBe(false);
 await expect(big.get('mail/raw')).rejects.toMatchObject({status:404});
});

// The shared state vectors (kv, locks, bigfile). A step's `expect` is a value to compare,
// {refused:{status,message_has}} for a daemon refusal, or {refused:true} for a refusal by client or daemon.
type StateStep = {[key:string]:any};
type StateCase = {id:string;fresh?:boolean;setup?:string[];steps:StateStep[]};
async function refused(where:string,step:StateStep,call:()=>Promise<any>):Promise<{refused:boolean;result?:any}> {
 const want=step.expect?.refused;
 if(!want) return {refused:false,result:await call()};
 let error:unknown;
 try { await call(); } catch(e) { error=e; }
 expect(error,`${where}: expected a refusal, got success`).toBeDefined();
 if(typeof want==='object') {
  expect(error,`${where}: ${String(error)}`).toBeInstanceOf(BusError);
  expect((error as InstanceType<typeof BusError>).status,where).toBe(want.status);
  if(want.message_has) expect((error as Error).message,where).toContain(want.message_has);
 }
 return {refused:true};
}
const stepValue=(step:StateStep):string|Uint8Array => step.repeat ? String(step.repeat.text).repeat(step.repeat.count)
 : step.value_b64 ? Uint8Array.from(Buffer.from(step.value_b64,'base64')) : (step.value ?? '');

for(const row of conformanceCases('kv') as unknown as StateCase[]) test(`shared kv vector ${row.id}`,async()=>{
 {
  const kv=bus('owner@fixture').record('jobs@fixture').kv;
  for(const [i,step] of row.steps.entries()) {
   const where=`${row.id} step ${i} ${step.op} ${step.name??''}`,kind=step.kind??'string',exp=step.expect??{};
   if(step.op==='set') {
    let value:any=stepValue(step);
    if(kind==='int') value=BigInt(value); else if(kind==='json') value=JSON.parse(value as string);
    await refused(where,step,()=>kv.set(kind,step.name,value,{mode:step.how??'set'}));
   } else if(step.op==='get') {
    const r=await refused(where,step,()=>kv.get(kind,step.name)); if(r.refused) continue;
    const got=r.result.value;
    if(exp.value_b64!==undefined) expect(Buffer.from(typeof got==='string'?Buffer.from(got):got).toString('base64'),where).toBe(exp.value_b64);
    else if(exp.length!==undefined) expect(got.length,where).toBe(exp.length);
    else if(exp.json!==undefined) expect(got,where).toEqual(exp.json);
    else expect(String(got),where).toBe(exp.value);
   } else if(step.op==='fill') {
    for(let n=0;n<step.count;n++) await kv.set(kind,step.prefix+n,'v',{mode:'add'});
   } else if(step.op==='delete') {
    const r=await refused(where,step,()=>kv.delete(kind,step.name)); if(!r.refused) expect(r.result,where).toBe(exp.deleted);
   } else if(step.op==='inc') {
    const r=await refused(where,step,()=>kv.increment(step.name,{by:BigInt(step.by)})); if(!r.refused&&exp.value!==undefined) expect(String(r.result),where).toBe(exp.value);
   } else if(step.op==='json') {
    const r=await refused(where,step,()=>kv.jsonApply(step.name,step.ops)); if(!r.refused&&exp.changed) expect((r.result.results??r.result).map((x:any)=>x.changed),where).toEqual(exp.changed);
   } else throw new Error(`${where}: unknown vector op`);
  }
 }
},30000);

for(const row of conformanceCases('locks') as unknown as StateCase[]) test(`shared lock vector ${row.id}`,async()=>{
 {
  const buses:{[key:string]:InstanceType<typeof Bus>}={owner:bus('owner@fixture'),worker:bus('#worker@fixture')};
  for(const setup of row.setup??[]) { expect(setup).toBe('worker-maintains-jobs'); await buses.owner!.record('jobs@fixture').manage({maintainers:['#worker@fixture']}); }
  for(const [i,step] of row.steps.entries()) {
   const where=`${row.id} step ${i} ${step.as} ${step.op} ${step.name??''}`,locks=buses[step.as]!.record('jobs@fixture').locks,exp=step.expect??{};
   const ttl=(step.ttl_s??0)*1000,calls:{[key:string]:()=>Promise<any>}={
    try:()=>locks.tryAcquire(step.name,{ttl}),
    acquire:()=>locks.acquire(step.name,{ttl,wait:(step.wait_s??0)*1000}),
    extend:()=>locks.extend(step.name,ttl),
    release:()=>locks.release(step.name),
    force:()=>locks.forceRelease(step.name),
    holders:()=>locks.holders()};
   expect(calls[step.op],where).toBeDefined();
   const r=await refused(where,step,calls[step.op]!); if(r.refused) continue;
   if(step.op==='force') expect(r.result,where).toBe(exp.displaced);
   if(step.op==='holders') expect(Object.fromEntries((r.result as any[]).map(h=>[h.name,h.holder])),where).toEqual(exp.holders);
  }
 }
});

for(const row of conformanceCases('bigfile') as unknown as StateCase[]) test(`shared bigfile vector ${row.id}`,async()=>{
 {
  const big=bus('owner@fixture').record('jobs@fixture').bigfile;
  for(const [i,step] of row.steps.entries()) {
   const where=`${row.id} step ${i} ${step.op} ${step.name??''}`,exp=step.expect??{};
   if(step.op==='put') {
    const raw=stepValue(step),value=typeof raw==='string'?Buffer.from(raw):raw;
    const r=await refused(where,step,()=>big.put(step.name,value,{ttl:step.ttl_s*1000,memory:!!step.memory,sha256:step.sha256})); if(r.refused) continue;
    for(const key of ['size','sha256','held','replaced']) if(exp[key]!==undefined) expect((r.result as any)[key]??false,`${where} ${key}`).toBe(exp[key]);
   } else if(step.op==='get') {
    const r=await refused(where,step,()=>big.get(step.name,'who' in step?{who:step.who as string}:{})); if(r.refused) continue;
    expect(r.result.data.toString(),where).toBe(exp.value);
    expect(r.result.info.sha256,where).toBe(createHash('sha256').update(r.result.data).digest('hex'));
    if(exp.sha256) expect(r.result.info.sha256,where).toBe(exp.sha256);
   } else if(step.op==='list') {
    const r=await refused(where,step,()=>big.list()); expect((r.result as any[]).map(k=>k.name),where).toEqual(exp.names);
   } else if(step.op==='delete') {
    const r=await refused(where,step,()=>big.delete(step.name)); if(!r.refused) expect(r.result,where).toBe(exp.deleted);
   } else throw new Error(`${where}: unknown vector op`);
  }
 }
},30000);


test('schedule limits travel, and a stranger reads one as missing',async()=>{
 const worker=bus('#worker@fixture'),caller=bus('#caller@fixture'),sched=worker.record('#worker@fixture').schedules;
 const {schedule,warning}=await sched.add({expr:'*/5 * * * *',target:'#caller@fixture',body:'tick',until:'2099-01-01T00:00:00Z',max_runs:3,max_late:'5m',disabled:true});
 expect([schedule.kind,schedule.enabled,schedule.max_runs,schedule.max_late,schedule.until,warning]).toEqual(['recurring',false,3,'5m','2099-01-01T00:00:00Z',undefined]);
 await expect(caller.record('#worker@fixture').schedules.get(schedule.id)).rejects.toMatchObject({status:404});
 const edited=await sched.edit(schedule.id,{in:'90s',target:'#caller@fixture',body:'once'});
 expect([edited.kind,edited.max_runs,edited.enabled]).toEqual(['once',undefined,true]);
 expect((await worker.schedules()).map(s=>s.id)).toContain(schedule.id);
});

for(const row of conformanceCases('schedule') as unknown as StateCase[]) test(`shared schedule vector ${row.id}`,async()=>{
 const owner=bus('owner@fixture'),worker=bus('#worker@fixture'),sched=owner.record('jobs@fixture').schedules;
 let id='';
 for(const [i,step] of row.steps.entries()) {
  const where=`${row.id} step ${i} ${step.op}`,exp=step.expect??{};
  if(step.op==='inbox') {
   expect(step.as,where).toBe('worker');
   const m=(await worker.consume({wait:5000}))!;
   expect(m,where).toBeTruthy();
   for(const [k,v] of Object.entries(exp)) expect((m as any)[k],`${where} ${k}`).toBe(v);
   continue;
  }
  const spec={expr:step.expr,in:step.in,at:step.at,target:step.target,body:step.body};
  const calls:{[key:string]:()=>Promise<any>}={
   add:async()=>(await sched.add(spec)).schedule, edit:()=>sched.edit(id,spec), get:()=>sched.get(id),
   enable:()=>sched.enable(id), disable:()=>sched.disable(id), run:()=>sched.run(id), delete:()=>sched.delete(id),
   list:()=>step.all?owner.schedules():sched.list()};
  expect(calls[step.op],where).toBeDefined();
  const r=await refused(where,step,calls[step.op]!); if(r.refused) continue;
  if(step.op==='add') id=r.result.id;
  if(step.op==='list') expect((r.result as any[]).map(s=>s.id),where).toEqual(exp.ids.map((w:string)=>w==='$schedule'?id:w));
  else if(step.op==='run') expect(r.result.outcome,where).toBe(exp.outcome);
  else if(step.op==='delete') expect(r.result,where).toBe(exp.deleted);
  else for(const [k,v] of Object.entries(exp)) expect(k==='outcomes'?(r.result.outcomes??[]).map((o:any)=>o.outcome):r.result[k],`${where} ${k}`).toEqual(v);
 }
},30000);

// Ordinary native calls over the same event vectors as every other adapter.
type EventStep = {as: 'owner'|'agent'|'third'|'worker'; op: string; body?: string; name?:string; changes?:Record<string,unknown>; inbox?:string; expect?:Record<string,unknown>; same_answer_as?:number};
for(const file of ['events','event-subscriptions']) {
const eventCases = conformanceCases(file) as unknown as Array<{id:string;fresh:boolean;steps:EventStep[]}>;
for (const row of eventCases) test(`shared ${file} vectors: ${row.id}`, async()=>{
 expect(row.fresh).toBe(true);
 const actors = {owner:bus('owner@fixture'), agent:bus('#caller@fixture'), third:bus('#outsider@fixture'), worker:bus('#worker@fixture')};
 let subscription='';
 const answers = new Map<number,string>();
 for(const [i,step] of row.steps.entries()) {
  const b=actors[step.as],where=`${row.id} step ${i} ${step.op}`;
  if(step.op==='call') {
   const out=await b.call('#bus',step.body!.replaceAll('$subscription',subscription),{timeout:5000});
   expect(out.kind,where).toBe('answer');
   if(out.kind!=='answer') throw new Error(where+' expected answer');
   answers.set(i,out.message.body);
   const value=JSON.parse(out.message.body);
   if(step.body!.startsWith('sub add ')&&!value.error) {subscription=value.id;expect(subscription,where+' subscription id').toBeTruthy();}
   for(const [path,want] of Object.entries(step.expect??{})) {
    const got=path.split('.').reduce((v,key)=>v[key],value);
    expect(got,where+' '+path).toEqual(typeof want==='string'?want.replaceAll('$subscription',subscription):want);
   }
   if(step.same_answer_as!==undefined) expect(out.message.body,where).toBe(answers.get(step.same_answer_as)!);
  } else if(step.op==='send') await b.send('#bus',step.body!);
  else if(step.op==='manage') await b.record(step.name!).manage(step.changes!);
  else if(step.op==='inbox') {
   const message=await b.consume({inbox:step.inbox,wait:300});
   if(step.expect?.empty) {expect(message,where+' inbox not empty').toBeNull();continue;}
   expect(message,where+' missing subscription copy').not.toBeNull();
   const value={...message!.envelope,body:JSON.parse(message!.body),wait:message!.envelope.wait??'',receipt:message!.receipt??'',re:message!.re??''};
   for(const [path,want] of Object.entries(step.expect!)) {
    const got=path.split('.').reduce((v:any,key)=>v[key],value);
    expect(got,where+' copy '+path).toEqual(want);
   }
   // Copies are non-waiting notices: no ack/done.
  } else throw new Error(where+' unsupported operation');
 }
},30000);
}

async function exampleEventLog(agent:InstanceType<typeof Bus>, owner:InstanceType<typeof Bus>, third:InstanceType<typeof Bus>) {
 const call=async(b:InstanceType<typeof Bus>,body:string)=>{
  const out=await b.call('#bus',body,{timeout:3000});
  if(out.kind!=='answer') throw new Error('event example expected answer');
  return JSON.parse(out.message.body);
 };
 const entry=(await call(agent,'write #caller@fixture alert disk full')).entry;
 const read=await call(owner,'read #caller@fixture');
 const logs=(await call(owner,'list')).logs;
 const privateRead=(await call(third,'read #caller@fixture')).error.code;
 const ownRead=(await call(agent,'read #caller@fixture')).error.code;
 return `written: ${entry.level} ${entry.text}\nowner reads: ${read.rings.alert.length} alert\nowner lists: ${logs[0].log}\na third party: ${privateRead}\nthe writer reading its own log: ${ownRead}`;
}
test('native event example uses the writer, Owner and unmanaged identity',async()=>{
 const output=await exampleEventLog(bus('#caller@fixture'),bus('owner@fixture'),bus('#outsider@fixture'));
 expect(output).toBe('written: alert disk full\nowner reads: 1 alert\nowner lists: #caller@fixture\na third party: forbidden\nthe writer reading its own log: forbidden');
},15000);

// Executed native subscription example; ordinary calls and consume, no helper.
async function exampleEventSubscription(agent:InstanceType<typeof Bus>,owner:InstanceType<typeof Bus>) {
 const call=async(b:InstanceType<typeof Bus>,body:string)=>{
  const out=await b.call('#bus',body,{timeout:5000});
  if(out.kind!=='answer') throw new Error('subscription example expected answer');
  const reply=JSON.parse(out.message.body);
  if(reply.error) throw new Error('subscription example refused: '+JSON.stringify(reply));
  return reply;
 };
 const row=await call(owner,'sub add jobs@fixture #caller@fixture alert');
 expect(row.id,'subscription id').toBeTruthy();
 const listed=(await call(owner,'sub list #caller@fixture')).subscriptions;
 expect(listed.length,'subscription listing').toBe(1);expect(listed[0].id).toBe(row.id);
 expect((await call(agent,'write #caller@fixture alert disk full')).deliveries.sent,'one copy sent').toBe(1);
 const copy=await owner.consume({inbox:'jobs@fixture',wait:300});
 expect(copy,'missing subscription copy').not.toBeNull();
 expect([copy!.from,copy!.topic,copy!.tag],'copy route').toEqual(['#bus','#caller@fixture','alert']);
 const entry=JSON.parse(copy!.body);
 expect([entry.level,entry.text],'copy body').toEqual(['alert','disk full']);
 expect([copy!.receipt??'',copy!.re??'',copy!.envelope.wait??''],'copy is a notice').toEqual(['','','']);
 // Do not ack/done a non-waiting notice.
 expect(await owner.consume({inbox:'jobs@fixture',wait:300}),'duplicate copy').toBeNull();
 expect((await call(owner,'sub delete '+row.id)).deleted,'subscription deletion').toBe(true);
 expect((await call(agent,'write #caller@fixture alert after cancellation')).deliveries.matched,'cancelled subscription matched').toBe(0);
 expect(await owner.consume({inbox:'jobs@fixture',wait:300}),'copy after cancellation').toBeNull();
 return 'listed: 1 subscription; copy: alert disk full; receipt: none for a notice; cancelled: no further copies';
}
test('native event subscription example copies once and cancels',async()=>{
 expect(await exampleEventSubscription(bus('#caller@fixture'),bus('owner@fixture'))).toBe('listed: 1 subscription; copy: alert disk full; receipt: none for a notice; cancelled: no further copies');
},15000);

test("a session's token goes to its own bus alone, and another bus's token to that bus",async()=>{
 let asked=0; const server=createServer((req,res)=>{asked++;res.end(req.url==='/identity'?'{"protocol":1,"protocol_min":1}':'{"you":"#me"}');}); servers.push(server);
 await new Promise<void>(resolve=>server.listen(0,'127.0.0.1',resolve));
 const other=`http://127.0.0.1:${(server.address() as import('node:net').AddressInfo).port}`;
 const names=['AGENT_BUS_ADDR','AGENT_BUS_TOKEN','AGENT_BUS_NAME','AGENT_BUS_TOKEN_BUS'], before=names.map(name=>process.env[name]);
 try {
  delete process.env.AGENT_BUS_NAME; process.env.AGENT_BUS_ADDR=other; process.env.AGENT_BUS_TOKEN='session-token';
  process.env.AGENT_BUS_TOKEN_BUS=`${createHash('sha256').update('session-token').digest('hex')} /run/session.sock`;
  for(const given of [{},{addr:other,token:'session-token'}]) {
   const error=await (async()=>{const b=Bus.connect(given);buses.push(b);await b.status();})().then(()=>undefined,e=>e as Error);
   expect(error?.message).toContain('/run/session.sock'); expect(error?.message).toContain(other); expect(error?.message).not.toContain('session-token');
  }
  expect(asked).toBe(0);
  process.env.AGENT_BUS_TOKEN='other-token'; const b=Bus.connect(); buses.push(b); expect((await b.status()).you).toBe('#me');
 } finally { names.forEach((name,i)=>{if(before[i]===undefined) delete process.env[name]; else process.env[name]=before[i];}); }
});
