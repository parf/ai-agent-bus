import { expect, test } from "bun:test";
import { spawn, type Subprocess } from "bun";
import { join } from "node:path";
import { startFixture, identity } from "../slack/daemon.ts";
import { Bus, type Message } from "../../clients/typescript/src/index.js";

async function until(check: () => Promise<boolean> | boolean) {
 const end=Date.now()+8000;
 while(Date.now()<end){if(await check())return;await Bun.sleep(25);}
 throw Error("routing fixture did not reach its barrier");
}

test("TG.9 reply routing uses the mapped sender and correlation, listed users only",async()=>{
 const fx=await startFixture();
 const self=`#telegram-router-${process.pid}@t`,a=`#alpha-${process.pid}@t`,b=`#beta-${process.pid}@t`;
 const token=await identity(fx,self),at=await identity(fx,a),bt=await identity(fx,b);
 const owner=Bus.connect({addr:fx.socket,token:fx.ownerToken});
 const A=Bus.connect({addr:fx.socket,token:at}),B=Bus.connect({addr:fx.socket,token:bt});
 const updates:any[]=[];const sent:any[]=[];let mid=100,seq=1;
 const api=Bun.serve({hostname:"127.0.0.1",port:0,async fetch(req){
  const method=new URL(req.url).pathname.split('/').pop();
  const body=await req.json() as any;
  if(method==='getUpdates') {const result=updates.filter(u=>u.update_id>=Number(body.offset));if(!result.length)await Bun.sleep(100);return Response.json({ok:true,result});}
  if(method==='sendMessage'){sent.push({...body,message_id:++mid});return Response.json({ok:true,result:{message_id:mid}});}
  return Response.json({ok:true,result:{id:99,username:"router_fixture"}});
 }});
 const config:any={default:"@parf",aliases:{"@parf":"100"},tags:{a,b},users:{42:"parf"}};
 await fx.call(fx.ownerToken,'POST','/configure',{name:self,config});
 await fx.call(fx.ownerToken,'POST','/secret',{name:self,secret:`TELEGRAM_BOT_TOKEN=fixture\nTELEGRAM_API_URL=http://127.0.0.1:${api.port}\n`});
 const log=join(fx.dir,'router.log');let agent:Subprocess|undefined;
 async function start(){
  agent=spawn(['bun','telegram.ts'],{cwd:import.meta.dir,env:{...process.env,AGENT_BUS_ADDR:fx.socket,AGENT_BUS_TOKEN:token,AGENT_BUS_NAME:self},stdout:Bun.file(log),stderr:Bun.file(log)});
  await until(async()=>Number((await fx.call(fx.ownerToken,'GET','/lookup?name='+encodeURIComponent(self))).readers)>0);
 }
 // Reads until `want` messages have arrived (bounded at 10 s, so a missing one still fails its
 // count assertion), then until a 50 ms quiet window; `want` 0 only observes the quiet window.
 async function drain(bus:Bus,want=0){const messages:Message[]=[];const limit=Date.now()+10000;for(;;){const m=await bus.consume({wait:messages.length>=want?50:500});if(!m){if(messages.length>=want||Date.now()>=limit)break;continue;}if(!m.receipt)messages.push(m);}return messages;}
 async function post(bus:Bus,topic:string,tag:string){
  const id=await bus.send(self,'post hello',{topic,tag});
  await until(()=>sent.length>0&&sent.at(-1).text.startsWith('hello'));
  const telegram=sent.at(-1).message_id;
  await until(async()=>{const state=(await owner.record(self).kv.get('string','reply_routes')).value;return String(state).includes('"'+id+'"');});
  await drain(bus);return {id,telegram};
 }
 async function incoming(text:string,reply?:number,user=42,chat=100,channel=false,messageId?:number){
  const id=++seq;
  updates.push({update_id:id,[channel?'channel_post':'message']:{message_id:messageId??id,date:1,text,...(channel?{}:{from:{id:user,username:'employee',first_name:'Employee',last_name:'Person'}}),chat:{id:chat,title:channel?'Company':'Fixture chat',type:channel?'channel':chat<0?'supergroup':'private'},...(reply===undefined?{}:{reply_to_message:{message_id:reply}})}});
  await until(async()=>{try{return Number((await owner.record(self).kv.get('string','offset')).value)>id;}catch(e){if((e as any).status===404)return false;throw e;}});
 }
 try{
  await start();
  const first=await post(A,'original-topic','first-tag');expect(sent.at(-1).text).toBe('hello\n\n#a');
  await post(B,'other-topic','second-tag');expect(sent.at(-1).text).toBe('hello\n\n#b');
  await incoming('reply to alpha',first.telegram);
  const replies=await drain(A,1);const wrong=await drain(B);
  expect(replies.length).toBe(1);expect(wrong.length).toBe(0);
  expect(replies[0]!.from).toBe(self);expect(replies[0]!.topic).toBe('original-topic');expect(replies[0]!.tag).toBe('first-tag');expect(replies[0]!.re).toBe(first.id);
  const replyNotice=sent.length;
  await B.request('POST','/send',{to:self,re:replies[0]!.message_id,topic:replies[0]!.reply_to!.topic,tag:replies[0]!.reply_to!.tag,body:'spoofed session answer'});
  await until(async()=>(await Bun.file(log).text()).includes('dropped unmatched session reply'));
  expect(sent.length).toBe(replyNotice);
  await A.reply(replies[0]!, 'session answer');
  await until(()=>sent.length>replyNotice);
  expect(sent.at(-1).text).toBe('session answer\n\n#a');
  expect(sent.at(-1).reply_to_message_id).toBe(2);
  expect(replies[0]!.body).toBe('[parf (TG)] reply to alpha');expect(replies[0]!.roles).not.toContain('owner');expect(replies[0]!.roles).not.toContain('maintainer');
  await incoming('#b tagged');expect((await drain(B,1)).map(m=>m.body)).toEqual(['[parf (TG)] tagged']);expect(await drain(A)).toEqual([]);
  await incoming(a+' full name');expect((await drain(A,1)).map(m=>m.body)).toEqual(['[parf (TG)] full name']);
  await incoming('private '+ 'z'.repeat(100),first.telegram,43);
  // The session whose post it answers hears of it once, without the refused text; nobody else does.
  const notices=await drain(A,1);
  expect(notices.length).toBe(1);expect(notices[0]!.from).toBe(self);expect(notices[0]!.topic).toBe('original-topic');expect(notices[0]!.tag).toBe('first-tag');
  expect(notices[0]!.body).toStartWith('Refused a reply to your post, nothing was routed: chat 100, ');expect(notices[0]!.body).toContain('sender 43');
  expect(notices[0]!.body).not.toContain('private');expect(notices[0]!.body).not.toContain('zz');
  expect(await drain(B)).toEqual([]);
  expect(sent.at(-1).text).toBe('we do not know you');
  const refused=await owner.call(self,'{"method":"refused"}',{timeout:3000});expect(refused.kind).toBe('answer');
  if(refused.kind==='answer')expect(JSON.parse(refused.message.body).senders).toMatchObject([{id:'43',username:'employee',name:'Employee Person',chat:'100',count:1}]);
  const forbidden=await A.call(self,'refused',{timeout:3000});expect(forbidden.kind).toBe('answer');if(forbidden.kind==='answer')expect(forbidden.message.body).toContain('requires owner or maintainer');
  const logs=await Bun.file(log).text();expect(logs).toContain('"user":"43"');expect(logs).toContain('@employee');expect(logs).toContain('Employee Person');expect(logs).toContain('Fixture chat');expect(logs).toContain('not a listed user');expect(logs).not.toContain('z'.repeat(41));
  const before=sent.length;await incoming('where does this go?');expect(sent.length).toBe(before+1);expect(sent.at(-1).text).toContain('did not understand');expect(sent.at(-1).text).toContain('#a');expect(sent.at(-1).text).toContain('#b');
  config.route=b;await fx.call(fx.ownerToken,'POST','/configure',{name:self,config});await incoming('fallback');expect((await drain(B,1)).map(m=>m.body)).toEqual(['[parf (TG)] fallback']);
  delete config.route;await fx.call(fx.ownerToken,'POST','/configure',{name:self,config});
  agent!.kill('SIGKILL');await agent!.exited;
  const state=JSON.parse(String((await owner.record(self).kv.get('string','reply_routes')).value));state.messages['100:'+first.telegram].until=Date.now()-1;
  await owner.record(self).kv.set('string','reply_routes',JSON.stringify(state),{mode:'set'});
  await start();
  await incoming('too late',first.telegram);expect(sent.at(-1).text).toBe('route expired or evicted; use #tag');expect(await drain(A)).toEqual([]);expect(await drain(B)).toEqual([]);
  await incoming('#a still the same session');expect((await drain(A,1)).map(m=>m.body)).toEqual(['[parf (TG)] still the same session']);
  // TG.10 exercises the actual channel_post receiver and configured group
  // scopes through the same real daemon, not just a router dependency mock.
  config.aliases['#friends']='-100';config.aliases['#company']='-200';config.route=b;
  config.chats={'#friends':{route:a,tags:false,anyone:true},'#company':{route:b}};
  await fx.call(fx.ownerToken,'POST','/configure',{name:self,config});
  await incoming('#b literal in friends',undefined,42,-100);expect((await drain(A,1)).map(m=>m.body)).toEqual(['[parf (TG)] #b literal in friends']);expect(await drain(B)).toEqual([]);
  await incoming('unlisted friend',undefined,77,-100);expect((await drain(A,1)).map(m=>m.body)).toEqual(['[Telegram user 77 (TG)] unlisted friend']);
  config.chats['#friends'].tags=true;config.chats['-400']={anyone:true};
  await fx.call(fx.ownerToken,'POST','/configure',{name:self,config});
  await incoming('#b stay in friends',undefined,77,-100);expect((await drain(A,1)).map(m=>m.body)).toEqual(['[Telegram user 77 (TG)] #b stay in friends']);expect(await drain(B)).toEqual([]);
  await incoming(b+' full name stays here',undefined,77,-100);expect((await drain(A,1)).length).toBe(1);expect(await drain(B)).toEqual([]);
  await incoming('no chat route',undefined,77,-400);expect(await drain(A)).toEqual([]);expect(await drain(B)).toEqual([]);expect(sent.at(-1).text).toContain('did not understand');

  await incoming('same sender elsewhere',undefined,77,100);expect(await drain(A)).toEqual([]);expect(await drain(B)).toEqual([]);expect(sent.at(-1).text).toBe('we do not know you');
  await incoming('company announcement',undefined,42,-200,true);expect((await drain(B,1)).map(m=>m.body)).toEqual(['[channel -200 (TG)] company announcement']);
  // Drop runs before routing, subscriptions and seen history; outgoing post is independent.
  config.aliases['#drop']='-500'; config.chats['#drop']={handler:'drop'};
  await fx.call(fx.ownerToken,'POST','/configure',{name:self,config});
  const dropBefore=sent.length;
  await incoming('#a discarded listed',undefined,42,-500);
  await incoming('discarded unknown',undefined,88,-500);
  expect(sent.length).toBe(dropBefore);expect(await drain(A)).toEqual([]);expect(await drain(B)).toEqual([]);
  const dropRead=await owner.call(self,'read #drop',{timeout:3000});
  expect(dropRead.kind).toBe('answer');if(dropRead.kind==='answer')expect(dropRead.message.body).not.toContain('discarded');
  const dropUsers=await owner.call(self,'users',{timeout:3000});
  expect(dropUsers.kind).toBe('answer');if(dropUsers.kind==='answer')expect(dropUsers.message.body).not.toContain('88');
  const dropRefused=await owner.call(self,'{"method":"refused"}',{timeout:3000});
  expect(dropRefused.kind).toBe('answer');if(dropRefused.kind==='answer')expect(JSON.parse(dropRefused.message.body).senders.some((x:any)=>x.id==='88')).toBe(false);
  const dropPost=await A.call(self,'post #drop still posts',{timeout:3000});expect(dropPost.kind).toBe('answer');
  expect(sent.length).toBe(dropBefore+1);expect(sent.at(-1).chat_id).toBe('-500');expect(sent.at(-1).text).toBe('still posts\n\n#a');
  const publication=await A.call(self,'post #company from a session',{timeout:3000});expect(publication.kind).toBe('answer');
  expect(sent.at(-1).chat_id).toBe('-200');expect(sent.at(-1).text).toBe('from a session\n\n#a');
  await incoming('from a session',undefined,42,-200,true,sent.at(-1).message_id);expect(await drain(A)).toEqual([]);expect(await drain(B)).toEqual([]);

 }finally{agent?.kill('SIGKILL');if(agent)await agent.exited;api.stop(true);await fx.stop();}
},60000);
