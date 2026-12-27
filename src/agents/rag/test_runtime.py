"""Real bus fixture and exported package; no provider HTTP and no live data."""
import concurrent.futures
import contextlib
from copy import deepcopy
import hashlib
import io
import json
import os
from pathlib import Path
import select
import socket
import subprocess
import sys
import tempfile
import threading
import time
import unittest
from types import SimpleNamespace

HERE=Path(__file__).resolve().parent
ROOT=HERE.parents[2]
sys.path[:0]=[str(HERE),str(ROOT/'src/clients/python'),str(ROOT/'src/agents/shared')]
from agent_bus import Bus,Refusal,CallDone,CallReply
from blocks import Blocks,Budget
from rag import Agent
from rules import dumps,RagError
from test_rag import Store,PROMPT
from test_rag import CFG
from test_retrieval import RetrievalStore


class OnDemand(unittest.TestCase):
    def test_it_ends_after_its_idle_time_unless_a_bulk_job_is_unfinished(self):
        import signal
        from unittest.mock import patch
        import rag
        ticks=[]
        class FakeAgent:
            def __init__(self,bus,cfg):pass
            def handle(self,message):return 'ok'
            def tick(self):ticks.append(1);return len(ticks)<4   # its one job ends before the fourth
        class FakeBus:
            config=None
            def __init__(self,**_):pass
            def __enter__(self):return self
            def __exit__(self,*_):return False
            def consume(self,*,wait):time.sleep(.02)
        handlers={n:signal.getsignal(n) for n in (signal.SIGTERM,signal.SIGINT)}
        self.addCleanup(lambda:[signal.signal(n,h) for n,h in handlers.items()])
        with patch.dict(os.environ,{'AGENT_BUS_IDLE':'0.05'}),patch.object(rag,'Bus',FakeBus),patch.object(rag,'Agent',FakeAgent),patch.object(rag,'POLL',.05):
            self.assertEqual(rag.main(),0)
        self.assertEqual(len(ticks),4)

    def test_a_request_past_its_deadline_gets_no_receipt_and_no_answer(self):
        import datetime
        import rag
        for seconds,want in ((-.1,[]),(60,['ack','reply'])):
            sent=[];end=(datetime.datetime.now(datetime.timezone.utc)+datetime.timedelta(seconds=seconds)).isoformat().replace('+00:00','Z')
            message=SimpleNamespace(deadline=end,ask=None,roles=[],body='{"method":"capabilities"}',envelope={'deadline':end},
                ack=lambda:sent.append('ack'),done=lambda:sent.append('done'),reply=lambda _:sent.append('reply'))
            with contextlib.redirect_stderr(io.StringIO()):rag.answer(Agent(None,None),message)
            self.assertEqual(sent,want)

    def test_a_message_still_arriving_at_the_idle_time_or_a_poll_is_answered(self):
        import signal,time
        from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
        from unittest.mock import patch
        import rag
        body=json.dumps({'message_id':'m1','from':'#caller@h','to':'#rag@h','topic':'t','tag':'g','body':'x'*20000}).encode()
        for idle,poll in ((.25,60),(1,.25)):   # the end, then a poll, falls into the read
            sent=[];reads=[]
            class Daemon(BaseHTTPRequestHandler):
                def log_message(self,*_):pass
                def answer(self,status,data=b'',split=False):
                    self.send_response(status);self.send_header('Content-Length',str(len(data)));self.end_headers()
                    if split:
                        self.wfile.write(data[:8192]);self.wfile.flush();time.sleep(.45);data=data[8192:]
                    self.wfile.write(data)
                def do_GET(self):
                    if self.path=='/identity':return self.answer(200,b'{"protocol":1,"protocol_min":1}')
                    if self.path=='/status':return self.answer(200,b'{"you":"#rag@h"}')
                    if not self.path.startswith('/consume'):return self.answer(404,b'{}')
                    reads.append(1)
                    if len(reads)==1:return self.answer(200,body,split=True)
                    time.sleep(.05);self.answer(204)
                def do_POST(self):
                    value=json.loads(self.rfile.read(int(self.headers['Content-Length'])))
                    if value.get('receipt')!='ack':sent.append(value.get('body'))
                    self.answer(200,b'{"message_id":"r1"}')
            class FakeAgent:
                def __init__(self,bus,cfg):pass
                def handle(self,message):return 'read %d'%len(message.body)
                def tick(self):return False
            server=ThreadingHTTPServer(('127.0.0.1',0),Daemon);server.daemon_threads=True
            threading.Thread(target=server.serve_forever,daemon=True).start()
            handlers={n:signal.getsignal(n) for n in (signal.SIGTERM,signal.SIGINT)}
            try:
                env={'AGENT_BUS_IDLE':str(idle),'AGENT_BUS_ADDR':'http://127.0.0.1:%d'%server.server_port,'AGENT_BUS_NAME':'#rag@h','AGENT_BUS_TOKEN':'fixture-only'}
                with self.subTest(idle=idle,poll=poll),patch.dict(os.environ,env),patch.object(rag,'Agent',FakeAgent),patch.object(rag,'POLL',poll):
                    self.assertEqual(rag.main(),0)
                    self.assertEqual(sent,['read 20000'])
            finally:
                for n,h in handlers.items():signal.signal(n,h)
                server.shutdown();server.server_close()


class Runtime(unittest.TestCase):
    def test_asks_bypass_core_and_secrets_and_exported_package(self):
        with tempfile.TemporaryDirectory() as directory:
            package=Path(directory)/'rag'
            subprocess.run([str(HERE/'package.sh'),str(package)],check=True,capture_output=True)
            for ask in ['help','help-json','help-config','help-secret','mcp','status','unknown-ask']:
                p=subprocess.run([str(package/'rag.py')],env={'PATH':os.environ['PATH'],'AGENT_BUS_ASK':ask,'AGENT_BUS_ADDR':'http://127.0.0.1:1','AGENT_BUS_NAME':'#fixture@invalid','AGENT_BUS_TOKEN':'fixture-only'},
                    input='invalid normal work',text=True,capture_output=True,timeout=2,cwd=directory)
                self.assertEqual(p.returncode,0,p.stderr)
                if ask=='help-json':
                    value=json.loads(p.stdout);self.assertEqual(value['version'],json.loads((HERE/'agent.json').read_text())['version']);self.assertIn('upsert',value['methods'])
                if ask=='unknown-ask':self.assertEqual(p.stdout.strip(),'unsupported: unknown-ask')
            agent=Agent(None,None)
            for ask in ['help','help-json','status','not-supported']:
                answer=agent.handle(SimpleNamespace(ask=ask,roles=[],body='normal-work-sentinel-7a68',envelope={}))
                self.assertNotIn('normal-work-sentinel-7a68',answer)
                if ask=='help-json':self.assertTrue(answer.startswith('{'),'help-json must be JSON')
                if ask=='help':self.assertIn('upsert',answer)
                if ask=='not-supported':self.assertEqual(answer,'unsupported: not-supported')
            # Asks are not data calls: the unconfigured instance answers them, and refuses every data call by name.
            self.assertIn('upsert',agent.handle(SimpleNamespace(ask='help',roles=[],body='',envelope={})))
            self.assertIn('RAG',agent.handle(SimpleNamespace(ask='status',roles=[],body='',envelope={})))
            for body in ('{"method":"list","namespace":"team"}','{"method":"search","namespace":"team","query":"tea"}','{"method":"keyword_index","namespace":"team"}'):
                self.assertEqual(agent.handle(SimpleNamespace(ask=None,roles=['owner'],body=body,envelope={})),'error: configure RAG block names and collection',body)
            self.assertEqual(json.loads((package/'agent.json').read_text())['version'],json.loads((HERE/'agent.json').read_text())['version'])
            self.assertTrue((package/'support/clients/python/agent_bus/client.py').is_file())
            self.assertTrue((package/'LICENSE.md').is_file())
            self.assertTrue((package/'licenses/NOTICE.md').is_file())
            self.assertTrue((package/'support/clients/LICENSE.md').is_file())
    def test_logs_never_include_source_or_invalid_method_text(self):
        from core import Core
        from test_rag import KV
        kv=KV();agent=Agent(None,CFG);agent.core=Core(CFG,Store(),kv)
        agent.core.cache.set('team','notes',PROMPT)
        log=io.StringIO();marker='private-source-sentinel-xyz'
        with contextlib.redirect_stderr(log):
            answer=agent.handle(SimpleNamespace(ask=None,roles=[],envelope={},body=dumps({'method':'upsert','namespace':'team','tableName':'notes','id':'a','data':marker,'source':'notes/a.md'})))
            refused=agent.handle(SimpleNamespace(ask=None,roles=[],envelope={},body=dumps({'method':marker})))
        self.assertIn(marker,answer);self.assertTrue(refused.startswith('error:'))
        self.assertNotIn(marker,log.getvalue())
        self.assertTrue(all(set(json.loads(line))=={'method','status'} for line in log.getvalue().splitlines()))

    def test_a_block_refusal_says_the_blocks_reason(self):
        class ReplyBus:
            def call(self,*args,**kwargs):return CallReply(SimpleNamespace(body='error: 429 rate limited, retry in 20s'))
        backend=Blocks(ReplyBus(),CFG);backend.begin(Budget())
        with self.assertRaisesRegex(RagError,'^voyage refused the request: 429 rate limited, retry in 20s$'):
            backend.invoke('voyage',{'method':'embed'})

    def test_terminal_done_is_not_a_provider_answer(self):
        class DoneBus:
            def call(self,*args,**kwargs):return CallDone(SimpleNamespace(body='{"status":"ok","result":{}}'))
        backend=Blocks(DoneBus(),CFG)
        with self.assertRaisesRegex(RagError,'did not answer'):
            backend.qdrant('GET','')

    def test_only_definite_first_write_refusals_claim_not_stored(self):
        from core import Core
        from rules import Unknown,parse
        from test_rag import KV
        for text,unknown in [('error: 499 proxy closed',True),('error: 429 retry later',True),
                             ('error: 408 timeout',True),('error: 409 conflict',True),
                             ('error: 422 invalid request',False),('error: requires write role',False)]:
            with self.subTest(reply=text):
                class ReplyBus:
                    def call(self,*args,**kwargs):return CallReply(SimpleNamespace(body=text))
                store=Store();kv=KV();app=Core(CFG,store,kv);app.cache.set('team','notes',PROMPT)
                original=store.qdrant;proxy=Blocks(ReplyBus(),CFG)
                def call(verb,path,body=None,write=False):
                    return proxy.qdrant(verb,path,body,write=write) if write else original(verb,path,body)
                store.qdrant=call
                with self.assertRaises(RagError) as error:
                    app.run(parse(dumps({'method':'upsert','namespace':'team','tableName':'notes','id':'a','data':'Tea','source':'notes/a.md'})))
                self.assertEqual(isinstance(error.exception,Unknown),unknown)
                if not unknown:self.assertIn('not stored; prior record unchanged',str(error.exception))
                if 'requires' in text:self.assertIn('grant missing',str(error.exception))
                self.assertEqual(store.points,{})

    def test_a_sender_never_learns_through_rag_which_records_exist(self):
        from core import Core
        from test_rag import KV
        fixture=Path(os.environ.get('RAG_BUS_FIXTURE',ROOT/'tmp/rag-client-fixture'))
        self.assertTrue(fixture.is_file(),'build clients/fixture for the isolated bus check')
        process=subprocess.Popen([str(fixture)],stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,text=True)
        buses=[];stop=threading.Event();thread=None
        try:
            ready,_,_=select.select([process.stdout],[],[],5)
            self.assertTrue(ready,'bus fixture ready')
            info=json.loads(process.stdout.readline())
            def bus(name):
                b=Bus(name,addr=info['addr'],token=info['tokens'][name],timeout=2);buses.append(b);return b
            owner=bus('owner@fixture');caller=bus('#caller@fixture');app=bus('#worker@fixture')
            raw=b'# Private\n';digest=hashlib.sha256(raw).hexdigest()
            # Hidden from both, readable by RAG alone, readable by both, and absent.
            for name,allow in (('#hidden@fixture',[]),('#half@fixture',[app.name]),('#both@fixture',[app.name,caller.name])):
                record=owner.record(name);record.register(kind='agent',allow=allow);record.bigfile.put('f',raw,ttl=60,memory=True)
            # The real reader on the real bus; only storage is a stand-in.
            reader=Blocks(app,CFG);reader.begin(Budget())
            store=Store();store.bigfile=reader.bigfile
            agent=Agent(None,{});agent.core=Core(CFG,store,KV());agent.core.cache.set('team','notes',PROMPT)
            thread=threading.Thread(target=lambda:app.serve(agent.handle,stop=stop,workers=1,drain_timeout=2),daemon=True);thread.start()
            def ask(record,name='f'):
                ref={'record':record,'name':name,'size':len(raw),'sha256':digest}
                return caller.call(app.name,dumps({'method':'bulk_upsert','namespace':'team','tableName':'notes','bigfile':ref}),timeout=200).message.body.replace(record,'<record>')
            refused=ask('#hidden@fixture')
            self.assertIn('bigfile_forbidden',refused)
            for record,name in (('#hidden@fixture','none'),('#half@fixture','f'),('#half@fixture','none'),('#absent@fixture','f')):
                with self.subTest(record=record,name=name):self.assertEqual(ask(record,name),refused)
            self.assertIn('bigfile_unavailable',ask('#both@fixture','none'),'an absent file is named only to one who may read the record')
            self.assertNotIn('bigfile_',ask('#both@fixture'),'an admitted sender gets past the read')
        finally:
            stop.set()
            if thread:thread.join(3)
            for b in buses:b.close()
            process.stdin.close();process.wait(timeout=5)

    def test_real_bus_uses_app_identity_and_grant_not_original_caller(self):
        fixture=Path(os.environ.get('RAG_BUS_FIXTURE',ROOT/'tmp/rag-client-fixture'))
        self.assertTrue(fixture.is_file(),'build clients/fixture for the isolated bus check')
        process=subprocess.Popen([str(fixture)],stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True)
        buses=[];servers=[]
        try:
            ready,_,_=select.select([process.stdout],[],[],5)
            self.assertTrue(ready,'bus fixture ready')
            info=json.loads(process.stdout.readline())
            def bus(name):
                b=Bus(name,addr=info['addr'],token=info['tokens'][name],timeout=2);buses.append(b);return b
            owner=bus('owner@fixture');caller=bus('#caller@fixture');app=bus('#worker@fixture');helper=bus('#helper@fixture')
            owner.record(helper.name).manage(allow=['#worker@fixture(write)'],roles=['read','write','admin'])
            seen=[];handler_errors=[]
            def serve(b,handler):
                stop=threading.Event();future=concurrent.futures.Future()
                def target():
                    try:b.serve(handler,stop=stop,workers=1,drain_timeout=2);future.set_result(None)
                    except BaseException as error:future.set_exception(error)
                thread=threading.Thread(target=target,daemon=True);thread.start();servers.append((stop,thread,future))
                end=time.monotonic()+2
                while not b._serving and time.monotonic()<end:time.sleep(.005)
                self.assertIsNotNone(b._serving)
            def block(message):
                seen.append((message.envelope['from'],tuple(message.roles),json.loads(message.body)))
                return '{"status":"ok","result":{"status":"completed"}}'
            serve(helper,block)
            backend=Blocks(app,CFG|{'qdrant':helper.name});backend.begin(Budget())
            def forward(message):
                # An application request's roles/envelope never become call options.
                try:backend.qdrant('PUT','/points?wait=true',{'points':[]},write=True)
                except Exception as error:
                    handler_errors.append(type(error).__name__);return 'handler failure'
                return 'completed'
            serve(app,forward)
            self.assertEqual(caller.call(app.name,'test original caller',timeout=3).message.body,'completed',str(handler_errors))
            self.assertEqual(len(seen),1)
            self.assertEqual(seen[0][0],app.name)
            self.assertEqual(seen[0][1],('write',))
            self.assertEqual(seen[0][2],{'method':'request','verb':'PUT','path':'/collections/notes/points?wait=true','body':'{"points":[]}'})
            with self.assertRaises(Refusal):caller.call(helper.name,'must not reach downstream',timeout=1)
            self.assertEqual(len(seen),1)
            # Replace the helper handler without changing its actual bus identity/grant.
            store=RetrievalStore();store.sparse=True
            def fake_blocks(message):
                seen.append((message.envelope['from'],tuple(message.roles),json.loads(message.body)))
                request=json.loads(message.body)
                if request['method']=='decide':return dumps(store.decide(json.loads(request['body'])))
                if request['path']=='/v1/embeddings':return dumps(store.embed(json.loads(request['body'])))
                body=json.loads(request['body']) if 'body' in request else None
                relative=request['path'].removeprefix('/collections/notes')
                write=request['verb'] in ('PUT','PATCH','DELETE') or '?wait=true' in relative
                result=store.qdrant(request['verb'],relative,body,write=write)
                return dumps({'status':'ok','result':result})
            helper._serving.handler=fake_blocks
            actual=Agent(app,CFG|{'qdrant':helper.name,'voyage':helper.name,'ai':helper.name})
            app._serving.handler=actual.handle
            def call(value):return json.loads(caller.call(app.name,dumps(value),timeout=3).message.body)
            def admin(value):return json.loads(owner.call(app.name,dumps(value),timeout=3).message.body)
            paid=len(store.paid)
            capabilities=call({'method':'capabilities'})
            self.assertEqual(capabilities['version'],json.loads((HERE/'agent.json').read_text())['version'])
            self.assertEqual(capabilities['modes'],['keyword','semantic','hybrid']);self.assertEqual(len(store.paid),paid)
            self.assertEqual(call({'method':'prompts','action':'set','namespace':'team','tableName':'notes','data':PROMPT}),{'status':'ok'})
            record=call({'method':'upsert','namespace':'team','tableName':'notes','id':'tea','data':'Tea','source':'notes/tea.md'})
            self.assertEqual(record['classification_ids'],{'drink':.8})
            self.assertEqual(call({'method':'get','namespace':'team','tableName':'notes','id':'tea'}),record)
            self.assertEqual(len(call({'method':'list','namespace':'team'})['records']),1)
            for mode in ('keyword','semantic','hybrid'):
                answer=call({'method':'search','namespace':'team','query':'tea','mode':mode})
                self.assertEqual(answer['mode'],mode);hit=answer['records'][0]
                self.assertEqual((hit['namespace'],hit['id'],hit['source'],hit['excerpt'],hit['chunk_index']),('team','tea','notes/tea.md','Tea',0))
                self.assertEqual(hit['content_hash'],record['content_hash']);self.assertEqual(hit['indexed_at'],record['indexed_at'])
                self.assertEqual(set(hit['scores']),{dict(keyword='bm25',semantic='dense',hybrid='rrf')[mode]})
            for ns in ('team','other'):
                self.assertEqual(call({'method':'prompts','action':'set','namespace':ns,'tableName':'notes','data':PROMPT}),{'status':'ok'})
            call({'method':'upsert','namespace':'other','tableName':'notes','id':'tea','data':'Other secret','source':'other.md'})
            self.assertEqual(admin({'method':'namespaces'})['namespaces'],[{'namespace':'other','count':1},{'namespace':'team','count':1}])
            before=deepcopy(store.points)
            denied=caller.call(app.name,dumps({'method':'drop_namespace','namespace':'team','confirm':'team'}),timeout=3).message.body
            self.assertIn('forbidden',denied);self.assertEqual(store.points,before)
            unconfirmed=owner.call(app.name,dumps({'method':'drop_namespace','namespace':'team'}),timeout=3).message.body
            self.assertIn('confirmation_required',unconfirmed);self.assertEqual(store.points,before)
            self.assertEqual(call({'method':'delete','namespace':'team','tableName':'notes','id':'tea'}),{'status':'ok'})
            missing=caller.call(app.name,dumps({'method':'get','namespace':'team','tableName':'notes','id':'tea'}),timeout=3).message.body
            self.assertIn('not_found',missing)
            self.assertEqual(call({'method':'get','namespace':'other','tableName':'notes','id':'tea'})['data'],'Other secret')
            self.assertEqual(admin({'method':'drop_namespace','namespace':'team','confirm':'team'}),{'status':'dropped','namespace':'team'})
            self.assertEqual(admin({'method':'namespaces'})['namespaces'],[{'namespace':'other','count':1}])
            self.assertEqual(admin({'method':'drop_namespace','namespace':'other','confirm':'other'})['status'],'dropped')
            self.assertTrue(all(item[0]==app.name and item[1]==('write',) for item in seen))
            self.assertEqual(store.points,{})
        finally:
            for stop,_,_ in servers:stop.set()
            for _,thread,_ in servers:thread.join(3)
            for b in buses:b.close()
            process.stdin.close();process.wait(timeout=5)
            process.stdout.close();process.stderr.close()
            for _,thread,future in servers:
                self.assertFalse(thread.is_alive(),'bus worker leaked')
                if future.done():future.result()
