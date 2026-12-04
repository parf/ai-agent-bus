"""Inline RAG calls wait outside the delivery round and wake it when they finish."""
import json
from pathlib import Path
import threading
import time
from types import SimpleNamespace

from test_filescan import Base, RAG, core, fs
from agent_bus.message import CallReply


class RagCalls(Base):
    def setUp(self):
        super().setUp()
        self.agent=self.make({'batch':1,'namespace':'vault','table':'notes','delete_pct':100})
        self.bus.kinds[RAG]='agent'
        self.requests=[];self.failures={};self.errors=[];self.gates={};self.records={}
        self.bus.call=self.rag_call

    def rag_call(self,target,body,*,timeout,**options):
        request=json.loads(body);method=request['method'];path=request.get('source',request['id'])
        self.requests.append((target,method,path,timeout))
        identity=(target,request['namespace'],request['tableName'],request['id'])
        if path in self.gates:
            entered,release=self.gates[path];entered.set()
            if not release.wait(3):raise TimeoutError('fixture was not released')
        if method=='delete':
            self.records.pop(identity,None)
            return CallReply(SimpleNamespace(body='{"status":"ok"}'))
        if method=='get':
            record=self.records.get(identity)
            answer=json.dumps({**record,'complete':True,'indexed_at':'2026-12-02T00:00:00Z'}) if record else 'error: not_found: record absent'
            return CallReply(SimpleNamespace(body=answer))
        failure=self.failures.get(path)
        if failure=='refused':return CallReply(SimpleNamespace(body='error: scripted refusal'))
        if failure=='timeout':raise TimeoutError('scripted timeout')
        if failure=='slow':
            time.sleep(min(timeout,6))
            if timeout<6:raise TimeoutError('RAG needed six seconds')
        answer={key:request[key] for key in fs.UPSERT_ECHO}
        self.records[identity]=answer
        return CallReply(SimpleNamespace(body=json.dumps(answer)))

    def start_timer(self,*,allow_scan=False):
        self.agent.scan()
        if not allow_scan:
            def unexpected_scan(**_):self.fail('a replay needs no scan or poll tick')
            self.agent.scan=unexpected_scan
        timer=core.PollTimer(3600,self.agent.tick,on_error=self.errors.append,immediate=False)
        self.agent.kick=timer.trigger;timer.start()
        self.addCleanup(timer.stop)

    def hold(self,path):
        entered,release=threading.Event(),threading.Event();self.gates[path]=(entered,release)
        self.addCleanup(release.set)
        return entered,release

    def until(self,predicate,message,seconds=2):
        deadline=time.monotonic()+seconds
        while time.monotonic()<deadline:
            if self.errors:raise self.errors[0]
            if predicate():return
            time.sleep(0.01)
        self.fail(message)

    def confirmed(self,sub_id):return self.agent.state.load()['subs'][sub_id]['confirmed']

    def test_a_six_second_rag_upsert_confirms_with_its_full_budget(self):
        self.put('slow.md','text');self.failures['slow.md']='slow';self.start_timer()
        sub=self.add(RAG,extra='as rag')['id']
        self.until(lambda:self.confirmed(sub)==1,'the six-second upsert never confirmed',seconds=8)
        self.assertEqual(self.requests,[(RAG,'upsert','slow.md',30.0)])

    def test_each_completion_alone_starts_the_next_file_of_a_slow_replay(self):
        paths=('a.md','b.md','c.md')
        for path in paths:self.put(path,path)
        self.start_timer()
        gates=[self.hold(path) for path in paths];sub=self.add(RAG,extra='as rag')['id']
        for index,(entered,release) in enumerate(gates):
            self.assertTrue(entered.wait(2),f'the replay stalled before {paths[index]}')
            self.assertFalse(any(next_entered.is_set() for next_entered,_ in gates[index+1:]),'more than one call opened')
            release.set()
        self.until(lambda:self.confirmed(sub)==3,'the completion round did not record all three confirmations')
        self.assertEqual([request[2] for request in self.requests],list(paths))
        self.assertEqual(self.errors,[])

    def test_refusal_and_timeout_each_wake_the_replay_without_an_immediate_retry(self):
        for path in ('a.md','b.md','c.md'):self.put(path,path)
        self.failures.update({'a.md':'refused','b.md':'timeout'});self.start_timer()
        sub=self.add(RAG,extra='as rag')['id']
        self.until(lambda:self.confirmed(sub)==1,'the replay stalled on a refusal or timeout')
        # A round saves completions before journaling its next batch. Wait
        # for that round to restore the markers for changes it did not send.
        with self.agent.state.hold(wait=2):
            state=self.agent.state.load()
            pending=self.call('status')['subscribers'][0]['pending']
        self.assertEqual([request[2] for request in self.requests],['a.md','b.md','c.md'])
        self.assertEqual(set(state['maybe'][sub]),{'b.md'},'only the timeout leaves an uncertain send')
        self.assertEqual(pending,2)

    def test_an_open_rag_call_leaves_other_subscribers_and_subscription_delete_free(self):
        self.put('a.md','one');self.agent.scan()
        ids=iter(('000000000001','000000000002'));self.agent.subs.id_factory=lambda:next(ids)
        sub=self.add(RAG,extra='as rag')['id'];self.add('#q@n.test')
        entered,release=self.hold('a.md')
        self.call('scan')
        self.assertTrue(entered.wait(2),'the RAG call did not start')
        self.assertIsNone(self.agent.rag_calls[RAG].outcome,'the scan returned before the RAG call answered')
        self.assertEqual([body['path'] for body in self.sent()],['a.md'],'queue delivery ran while RAG was waiting')
        self.assertEqual(self.call(f'sub delete {sub}'),{'deleted':True})
        release.set()
        self.until(lambda:self.agent.rag_calls[RAG].outcome is not None,'the outstanding call did not finish')
        self.agent._round(retry_rag=False)
        self.assertNotIn(sub,self.agent.state.load()['subs'])
        self.assertEqual(self.agent.rag_calls,{})

    def test_same_target_delete_goes_before_new_upserts_once_the_open_call_finishes(self):
        initial_round_finished=threading.Event()
        tick=self.agent.tick

        def tick_and_note_confirmation():
            tick()
            # The confirmation can be read before the delivery round releases the state hold.
            if any(row['confirmed'] for row in self.agent.state.load()['subs'].values()):
                initial_round_finished.set()

        self.agent.tick=tick_and_note_confirmation
        self.put('z.md','known');self.start_timer(allow_scan=True)
        sub=self.add(RAG,extra='as rag')['id']
        self.until(initial_round_finished.is_set,'the initial upsert did not confirm')
        self.assertEqual(self.confirmed(sub),1)
        entered,release=self.hold('b.md');self.put('b.md','held')
        scan=self.call('scan')
        self.assertEqual(scan.get('created_or_changed'),1,scan)
        self.assertTrue(entered.wait(2),'the second upsert did not start')
        (Path(self.root)/'z.md').unlink();self.put('a.md','fresh')
        scan=self.call('scan')
        self.assertEqual((scan.get('deleted'),scan.get('created_or_changed')),(1,1),scan)
        self.assertEqual([(method,path) for _,method,path,_ in self.requests],[('upsert','z.md'),('upsert','b.md')])
        release.set()
        self.until(lambda:self.confirmed(sub)==4,'the delete and fresh file did not confirm')
        self.assertEqual([(method,path) for _,method,path,_ in self.requests],
                         [('upsert','z.md'),('upsert','b.md'),('delete','z.md'),('upsert','a.md')])

    def test_two_subscriptions_to_one_target_take_turns(self):
        for path in ('a1.md','a2.md','b1.md','b2.md'):self.put(path,path)
        self.agent.scan();self.agent.subs.id_factory=iter(('000000000001','000000000002')).__next__
        first=self.add(RAG,extra='/^a/ as rag')['id'];second=self.add(RAG,extra='/^b/ as rag')['id']
        self.start_timer();self.agent._kick_round()
        self.until(lambda:self.confirmed(first)==self.confirmed(second)==2,'both subscriptions should finish')
        self.assertEqual([path for _,_,path,_ in self.requests],['a1.md','b1.md','a2.md','b2.md'])

    def test_a_restart_checks_the_journaled_upsert_before_resending(self):
        self.put('a.md','one');sub=self.add(RAG,extra='as rag')['id']
        entered,release=self.hold('a.md');self.call('scan')
        self.assertTrue(entered.wait(2),'the upsert did not start')
        self.assertIn('a.md',self.agent.state.load()['maybe'][sub])
        release.set()
        self.until(lambda:self.agent.rag_calls[RAG].outcome is not None,'RAG did not store the file')
        # The old process leaves before any round records its response.
        self.agent=self.make({'batch':1,'namespace':'vault','table':'notes'});self.call('scan')
        self.assertEqual(self.confirmed(sub),1)
        self.assertEqual([(method,path) for _,method,path,_ in self.requests],[('upsert','a.md'),('get','a.md')])
