"""Watched RAG replays driven by replies and a fake clock, without a poll."""
import heapq
import itertools
import json
import queue
import threading
from types import SimpleNamespace

from test_sync import LARGE, RAG, SyncBase, fs, msg
from agent_bus.errors import BusTimeout, Refusal
from agent_bus.message import CallReply


class BigfileReplay(SyncBase):
    CONFIG={'mode':'poll','namespace':'vault','table':'notes'}

    def prepare(self,batch,files):
        self.pending_round=False;self.kicks=0;self.timers=[]
        self.sequence=itertools.count();self.worker_started=queue.Queue()
        self.requests=[];self.active={};self.peak=0;self.alarms=[]
        self.addCleanup(self.stop_workers)
        self.original_call=self.bus.call;self.bus.call=self.call_rag
        self.install(self.make({'batch':batch}))
        for name,text in files.items():self.put(name,text)
        self.agent.scan()
        self.scan_files=self.agent.scan
        self.no_passive_scans()
        sub=json.loads(self.agent.handle(msg(f'sub add {RAG} as rag vault notes')))
        self.assertNotIn('error',sub,sub);self.sub_id=sub['id']
        self.drain()

    def install(self,agent):
        self.agent=agent;agent.kick=self.kick
        agent.after=lambda delay,callback:self.alarms.append(self.schedule(delay,callback))
        def start(target,call,payload):
            worker=threading.Thread(target=agent._rag_call,args=(target,call,payload),daemon=True)
            worker.start()
            request=self.worker_started.get(timeout=2)
            request.worker=worker;request.call=call
        agent._start_rag_call=start

    def no_passive_scans(self):
        def unexpected_scan(**_):self.fail('the replay needed a scan or poll')
        self.agent.scan=unexpected_scan

    def kick(self):
        self.kicks+=1;self.pending_round=True

    def drain(self):
        for _ in range(20):
            if not self.pending_round:return
            self.pending_round=False
            self.agent.tick()
            self.assertLessEqual(self.peak,1,'more than one upsert was in flight for a RAG target')
        self.fail('too many delivery rounds without new outcomes')

    def schedule(self,delay,callback):
        due=self.wall.now+delay
        heapq.heappush(self.timers,(due,next(self.sequence),callback))
        return due

    def advance(self,seconds):
        end=self.wall.now+seconds
        while self.timers and self.timers[0][0]<=end:
            due,_,callback=heapq.heappop(self.timers)
            self.wall.now=due;callback()
        self.wall.now=end

    def call_rag(self,target,body,*,timeout,**options):
        upsert=json.loads(body)
        if upsert['method']!='upsert':return self.original_call(target,body,timeout=timeout,**options)
        request=SimpleNamespace(target=target,body=upsert,timeout=timeout,options=options,release=threading.Event(),done=False)
        self.requests.append(request)
        self.active[target]=self.active.get(target,0)+1
        self.peak=max(self.peak,self.active[target])
        self.schedule(timeout,lambda:self.finish(request,'timeout'))
        self.worker_started.put(request)
        request.release.wait()
        self.active[target]-=1
        if request.outcome=='timeout':raise BusTimeout()
        if request.outcome=='refused':return CallReply(SimpleNamespace(body='error: scripted refusal'))
        if request.outcome=='send_refused':raise Refusal(403,'scripted refusal')
        return self.reply(request)

    @staticmethod
    def reply(request):
        return CallReply(SimpleNamespace(body=json.dumps({key:request.body[key] for key in fs.UPSERT_ECHO})))

    def record(self,request):
        body=request.body
        self.bus.records[(body['namespace'],body['tableName'],body['id'])]={key:body[key] for key in fs.UPSERT_ECHO}

    def finish(self,request,outcome='ok'):
        if request.done:return
        if outcome=='ok':self.record(request)
        request.done=True;request.outcome=outcome;request.release.set()
        request.worker.join(2)
        self.assertFalse(request.worker.is_alive(),'fixture call did not return')

    def stop_workers(self):
        for request in self.requests:
            self.finish(request,'timeout')

    def paths(self):
        return [request.body['source'] for request in self.requests]

    def marks(self):
        return set(self.agent.state.load()['marks'][self.sub_id])

    def check_bigfile(self,request):
        self.bus.check_reference(request.body)
        self.assertEqual((request.timeout,request.options),(fs.LARGE_WAIT,{'ttl':fs.LARGE_WAIT,'topic':'filescan'}))

    def test_bigfile_first(self):
        for batch in (1,20):
            with self.subTest(batch=batch):
                self.prepare_case(batch,{'a.md':LARGE,'b.md':'inline'})
                self.assertEqual(self.paths(),['a.md'])
                self.check_bigfile(self.requests[0])
                self.finish(self.requests[0]);self.drain()
                self.assertEqual(self.paths(),['a.md','b.md'],'replay stalled after a bigfile reply')
                self.finish(self.requests[1]);self.drain()
                self.assertEqual(self.marks(),{'a.md','b.md'})

    def test_two_bigfiles_in_order(self):
        for batch in (1,20):
            with self.subTest(batch=batch):
                self.prepare_case(batch,{'a.md':LARGE,'b.md':LARGE+'second'})
                self.assertEqual(self.paths(),['a.md'])
                self.finish(self.requests[0]);self.drain()
                self.assertEqual(self.paths(),['a.md','b.md'])
                self.check_bigfile(self.requests[1])
                self.finish(self.requests[1]);self.drain()
                self.assertEqual(self.marks(),{'a.md','b.md'})

    def test_bigfile_after_inline_timeout(self):
        for batch in (1,20):
            with self.subTest(batch=batch):
                self.prepare_case(batch,{'a.md':'inline','b.md':LARGE,'c.md':'last'})
                self.assertEqual(self.requests[0].timeout,fs.RAG_WAIT)
                self.advance(fs.RAG_WAIT);self.drain()
                self.assertEqual(self.paths(),['a.md','b.md'])
                self.check_bigfile(self.requests[1])
                self.finish(self.requests[1]);self.drain()
                self.finish(self.requests[2]);self.drain()
                self.assertEqual(self.marks(),{'b.md','c.md'})
                self.assertEqual(set(self.agent.state.load()['maybe'][self.sub_id]),{'a.md'})

    def test_missing_bigfile_reply_kicks_at_deadline_and_late_reply_does_not(self):
        for batch in (1,20):
            with self.subTest(batch=batch):
                self.prepare_case(batch,{'a.md':LARGE,'b.md':'inline'})
                old=self.requests[0];self.record(old)
                kicks=self.kicks
                self.advance(fs.LARGE_WAIT-1);self.drain()
                self.assertEqual((self.kicks,self.paths()),(kicks,['a.md']))
                self.advance(1);self.assertEqual(self.kicks,kicks+1);self.drain()
                self.assertEqual(self.paths(),['a.md','b.md'],'no wake at the bigfile deadline')
                kicks=self.kicks
                self.agent._finish_rag_call(RAG,old.call,self.reply(old),None)
                self.assertEqual(self.kicks,kicks,'a late reply woke the next round again')
                self.finish(self.requests[1]);self.drain()
                self.assertEqual(self.marks(),{'a.md','b.md'})

    def test_restart_with_ambiguous_bigfile_arms_one_deadline(self):
        for batch in (1,20):
            with self.subTest(batch=batch):
                self.prepare_case(batch,{'a.md':LARGE,'b.md':'inline'})
                old=self.requests[0]
                with self.agent.state.hold():
                    data=self.agent.state.load()
                    data['maybe'][self.sub_id]['a.md']='?'
                    self.agent.state.save(data)
                self.agent.kick=None
                self.finish(old,'timeout')
                self.install(self.make({'batch':batch}));self.no_passive_scans()
                self.bus.check_error=True
                self.agent._kick_round();self.drain()
                self.assertEqual(self.paths(),['a.md'])
                self.agent._kick_round();self.drain()
                self.assertEqual(self.alarms,[old.call.until],'a restart may arm only one deadline')
                self.bus.check_error=False;self.record(old)
                kicks=self.kicks
                self.advance(fs.LARGE_WAIT);self.assertEqual(self.kicks,kicks+1)
                self.drain();self.assertEqual(self.paths(),['a.md','b.md'])
                self.finish(self.requests[1]);self.drain()
                self.assertEqual(self.marks(),{'a.md','b.md'})

    def test_bigfile_refusal_releases_the_shared_slot(self):
        for batch,outcome in ((1,'refused'),(20,'send_refused')):
            with self.subTest(batch=batch,outcome=outcome):
                self.prepare_case(batch,{'a.md':LARGE,'b.md':'inline'})
                self.finish(self.requests[0],outcome);self.drain()
                self.assertEqual(self.paths(),['a.md','b.md'])
                self.finish(self.requests[1]);self.drain()
                self.assertEqual(self.marks(),{'b.md'})
                self.assertNotIn('a.md',self.agent.state.load()['maybe'][self.sub_id])

    def test_manual_scan_cannot_open_a_second_rag_call_but_delivers_to_a_queue(self):
        for batch in (1,20):
            with self.subTest(batch=batch):
                self.prepare_case(batch,{'a.md':LARGE})
                target='other-queue';sent=[]
                original_send=self.bus.send
                def send(to,body,**options):
                    if to==target:sent.append(json.loads(body)['path'])
                    else:return original_send(to,body,**options)
                self.bus.send=send
                reply=json.loads(self.agent.handle(msg(f'sub add {target}')))
                self.assertNotIn('error',reply,reply)
                self.put('b.md','inline')
                self.agent.scan=self.scan_files
                reply=json.loads(self.agent.handle(msg('scan')))
                self.assertNotIn('error',reply,reply);self.no_passive_scans();self.drain()
                self.assertEqual(self.paths(),['a.md'])
                self.assertEqual(set(sent),{'a.md','b.md'})
                self.finish(self.requests[0]);self.drain()
                self.finish(self.requests[1]);self.drain()
                self.assertEqual(self.marks(),{'a.md','b.md'})

    def prepare_case(self,batch,files):
        # Each batch size uses its own FileScan, store and clock.
        self.doCleanups()
        self.setUp()
        self.prepare(batch,files)
