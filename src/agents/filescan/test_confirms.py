"""FileScan delivery to an agent that confirms each change (`sub add <agent> confirms`), against a fake confirming agent.

The fake keeps every call open until the test answers it, and honours the timeout the call was given: an answer that comes
later than that timeout is a timeout, as at the bus."""
import hashlib
import json
import os
import sys
import threading
import time
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

HERE=Path(__file__).resolve().parent
sys.path.insert(0,str(HERE));sys.path.insert(0,str(HERE.parent/'shared'));sys.path.insert(0,str(HERE.parents[1]/'clients/python'))
import filescan as fs
import change_sync as core
import test_filescan as base
from agent_bus.errors import BusTimeout, Refusal
from agent_bus.message import CallDone, CallReply

AGENT='#memex@n.test';OTHER='#memex2@n.test';QUEUE='#q@n.test'
OK=json.dumps({'status':'ok'})


class ConfirmBus(base.BigBus):
    """The bus with a confirming agent on it: a call to an agent stays open until `answer` gives it a reply."""
    def __init__(self):
        super().__init__();self.guard=threading.Lock();self.open=[];self.made=[];self.most=0
        self.kinds[AGENT]='agent';self.kinds[OTHER]='agent'

    def call(self,to,body,*,timeout,**options):
        entry={'to':to,'body':json.loads(body),'timeout':timeout,'event':threading.Event(),'reply':None,'after':0.0}
        with self.guard:
            self.open.append(entry);self.made.append(entry);self.most=max(self.most,len(self.open))
        entry['event'].wait(20)   # the test answers or lets go; never a real 30 s wait
        with self.guard:self.open.remove(entry)
        reply=entry['reply']
        if reply is None or entry['after']>timeout:raise BusTimeout()
        if reply=='done':return CallDone(SimpleNamespace(body=''))
        if reply=='send refused':raise Refusal(403,'refused')
        return CallReply(SimpleNamespace(body=reply))


class Confirms(base.Base):
    def setUp(self):
        super().setUp();self.bus=ConfirmBus();self.timers=[];self.agent=self.make({'max_file_size':'64B'})
        self.timers=[];self.agent.after=lambda delay,run:self.timers.append((delay,run))   # the 60 s retry, fired by hand
        self.addCleanup(self.let_go)

    def make(self,config):
        agent=super().make(config);agent.after=lambda delay,run:self.timers.append((delay,run));return agent   # the retry timer, fired by hand

    def let_go(self):
        with self.bus.guard:waiting=list(self.bus.open)
        self.release(waiting)

    def release(self,entries,reply=None,after=0.0):
        """Answer these open calls (None: let them time out) and wait until each has left the bus and written its outcome."""
        for entry in entries:
            entry['reply']=reply;entry['after']=after;entry['event'].set()
        def ended():
            with self.bus.guard:return not any(e in self.bus.open for e in entries)
        self.until(ended,'the answered calls to leave the bus');self.idle()

    def until(self,condition,what):
        end=time.monotonic()+5
        while not condition():
            if time.monotonic()>end:self.fail('timed out waiting for '+what)
            time.sleep(0.002)

    def idle(self):
        """Every answered call has written its outcome: the agent's count of open calls is the bus's."""
        self.until(lambda:self.agent.confirm_open==len(self.bus.open),'the answered calls to end')

    def scan(self):
        r=self.call('scan');self.assertNotIn('error',r,r);return r

    def waiting(self,path=None,to=None):
        with self.bus.guard:return [e for e in self.bus.open if (path is None or e['body']['path']==path) and (to is None or e['to']==to)]

    def answer(self,path,reply,after=0.0,to=None):
        found=self.waiting(path,to);self.assertEqual(len(found),1,f'one open call for {path}: {found}')
        self.release(found,reply,after)

    def sub(self,sub_id=None):
        rows=self.call('sub list')['subscriptions']
        return rows[0] if sub_id is None else next(r for r in rows if r['id']==sub_id)

    def sha(self,text):return hashlib.sha256(text.encode()).hexdigest()


class Contract(Confirms):
    def test_an_ok_reply_marks_the_change_tracked_and_it_is_never_sent_again(self):
        self.add(AGENT,'confirms');self.put('a.md','one');self.scan()
        call=self.waiting('a.md')[0]
        self.assertEqual({k:call['body'][k] for k in ('change','path','sha256','text')},{'change':'created','path':'a.md','sha256':self.sha('one'),'text':'one'},'the message a queue gets')
        self.assertEqual(call['timeout'],30.0)
        self.assertEqual(self.sub()['pending'],1,'open is not confirmed')
        self.answer('a.md',OK);self.scan()
        row=self.sub();self.assertEqual((row['pending'],row['confirmed'],row['sent']),(0,1,1))
        self.scan();self.scan();self.assertEqual(len(self.bus.made),1)

    def test_created_changed_renamed_and_deleted_are_each_called_once_and_confirmed(self):
        self.agent=self.make({'delete_pct':100});self.put('keep.txt','k')   # the mass-delete guard is not this test's subject
        sub_id=self.add(AGENT,r'/\.md$/ confirms')['id'];marks=lambda:self.agent.state.load()['marks'][sub_id]
        self.put('a.md','one');self.scan();self.answer('a.md',OK);self.scan()
        self.assertEqual(marks(),{'a.md':self.sha('one')})
        self.put('a.md','two two');self.scan();self.answer('a.md',OK);self.scan()
        self.assertEqual(marks(),{'a.md':self.sha('two two')})
        os.rename(Path(self.root)/'a.md',Path(self.root)/'b.md');self.agent.hints['b.md']=('a.md',self.agent.clock())   # what the watch pairs
        self.scan();self.assertEqual(self.waiting('b.md')[0]['body']['old_path'],'a.md')
        self.assertEqual(marks(),{'a.md':self.sha('two two')},'an open rename moved no mark')
        self.answer('b.md',OK);self.scan()
        self.assertEqual(marks(),{'b.md':self.sha('two two')},'the rename is one change: the old path\'s mark went with it')
        (Path(self.root)/'b.md').unlink();self.scan();self.answer('b.md',OK);self.scan()
        self.assertEqual(marks(),{},'the confirmed delete took the mark')
        self.assertEqual([e['body']['change'] for e in self.bus.made],['created','changed','renamed','deleted'],'one call each, no stray delete or create')
        row=self.sub();self.assertEqual((row['sent'],row['confirmed'],row['dropped'],row['pending']),(4,4,0,0))
        self.assertEqual(self.agent.state.load()['maybe'][sub_id],{});self.scan();self.assertEqual(len(self.bus.made),4)

    def test_an_error_reply_leaves_it_pending_and_the_next_file_goes_in_the_same_round(self):
        self.add(AGENT,'confirms');self.put('a.md','one');self.put('b.md','two');self.scan()
        self.assertEqual(sorted(e['body']['path'] for e in self.waiting()),['a.md','b.md'],'both went in one round')
        self.answer('a.md',json.dumps({'error':{'code':'store_failed','text':'no'}}));self.answer('b.md',OK);self.scan()
        row=self.sub();self.assertEqual((row['pending'],row['confirmed']),(1,1),'b is tracked, a is not')
        self.assertEqual([e['body']['path'] for e in self.waiting()],['a.md'],'a went again on the next round')
        self.assertEqual(self.sub()['dropped'],1)

    def test_a_reply_that_says_ok_and_error_or_is_not_json_does_not_confirm(self):
        self.add(AGENT,'confirms');self.put('a.md','one')
        for reply in (json.dumps({'status':'ok','error':'x'}),'ok','error: no','"ok"',json.dumps({'status':'done'}),'send refused'):
            self.scan();self.answer('a.md',reply)
        self.scan();self.assertEqual((self.sub()['confirmed'],self.sub()['pending']),(0,1))

    def test_no_reply_leaves_it_pending_and_it_goes_again_on_the_next_round_not_sooner(self):
        self.add(AGENT,'confirms');self.put('a.md','one');self.scan()
        self.scan();self.scan()
        self.assertEqual(len(self.bus.made),1,'an open call is never doubled')
        self.answer('a.md',None)   # the 30 s pass with no reply
        time.sleep(0.05);self.assertEqual(len(self.bus.made),1,'a timeout asks for no round of its own')
        self.assertEqual(self.sub()['pending'],1)
        self.scan();self.assertEqual(len(self.bus.made),2,'the next round sends it again')
        self.scan();self.assertEqual(len(self.bus.made),2)

    def test_an_ok_for_an_older_version_does_not_confirm_the_newer_one(self):
        self.add(AGENT,'confirms');self.put('a.md','one');self.scan()
        self.put('a.md','two two');self.scan()
        self.assertEqual(len(self.bus.made),1,'one call per path at a time, whatever the version')
        self.answer('a.md',OK);self.scan()   # the ok is for `one`
        self.assertEqual((self.sub()['confirmed'],self.sub()['pending']),(0,1),'the old ok confirmed nothing')
        marks=self.agent.state.load()['marks'][self.sub()['id']];self.assertNotIn('a.md',marks)
        call=self.waiting('a.md')[0];self.assertEqual(call['body']['sha256'],self.sha('two two'),'the newer version went')
        self.answer('a.md',OK);self.scan();self.assertEqual((self.sub()['confirmed'],self.sub()['pending']),(1,0))

    def test_a_late_ok_for_a_create_does_not_confirm_the_same_content_created_again_after_a_delete(self):
        self.agent=self.make({'delete_pct':100});self.put('keep.txt','k')   # the mass-delete guard is not this test's subject
        self.add(AGENT,r'/a\.md$/ confirms');self.put('a.md','one');self.scan()
        (Path(self.root)/'a.md').unlink();self.scan()   # the delete is pending while the create's call is open
        self.answer('a.md',OK)
        self.put('a.md','one');self.scan()
        self.assertEqual(self.sub()['confirmed'],0,'the ok was for a change that is no longer the pending one')
        self.assertEqual(self.sub()['pending'],1);self.assertEqual(len(self.waiting('a.md')),1)

    def test_a_done_receipt_does_not_confirm_a_confirms_subscription_and_the_core_rule_is_as_before(self):
        self.add(AGENT,'confirms');self.put('a.md','one');self.scan();self.answer('a.md','done');self.scan()
        self.assertEqual((self.sub()['confirmed'],self.sub()['pending']),(0,1))
        self.assertTrue(core.reply_ok(CallDone(SimpleNamespace(body=''))),'the core still counts done for the paths that use it')
        self.assertFalse(fs.confirm_ok(CallDone(SimpleNamespace(body=''))))

    def test_an_ok_after_ten_seconds_but_within_thirty_confirms_and_one_after_thirty_does_not(self):
        self.add(AGENT,'confirms');self.put('a.md','one');self.put('b.md','two');self.scan()
        self.answer('a.md',OK,after=12.0);self.answer('b.md',OK,after=31.0);self.scan()
        self.assertEqual((self.sub()['confirmed'],self.sub()['pending']),(1,1))
        self.assertEqual({e['timeout'] for e in self.bus.made},{30.0})

    def test_a_queue_beside_it_is_confirmed_by_the_send_as_before(self):
        self.add(QUEUE);self.add(AGENT,'confirms');self.put('a.md','one');self.scan()
        rows={r['target']:r for r in self.call('sub list')['subscriptions']}
        self.assertEqual((rows[QUEUE]['confirmed'],rows[QUEUE]['pending']),(1,0));self.assertEqual(rows[AGENT]['pending'],1)
        self.assertEqual(len(self.bus.sent),1);self.assertEqual(self.bus.sent[0][2],{'topic':'filescan','tag':'change'})

    def test_a_refusal_warns_once_per_path_and_version_across_several_rounds(self):
        self.add(AGENT,'confirms');self.put('a.md','one')
        for _ in range(4):
            self.scan();self.answer('a.md',json.dumps({'error':'no'}))
        self.assertEqual(self.warnings.count('refused'),1,'four refusals of one version')
        self.put('a.md','two two');self.scan();self.answer('a.md',json.dumps({'error':'no'}));self.scan();self.answer('a.md',json.dumps({'error':'no'}))
        self.assertEqual(self.warnings.count('refused'),2,'a new version warns once more')

    def test_a_restart_forgets_the_open_calls_and_sends_the_pending_changes_again(self):
        self.add(AGENT,'confirms');self.put('a.md','one');self.scan()
        self.agent=self.make({'max_file_size':'64B'});self.scan()
        self.assertEqual(len(self.bus.made),2,'at least once: the restarted instance does not know the call that is still open')
        old=self.waiting('a.md');self.assertEqual(len(old),2)
        for entry in old:entry['reply']=OK;entry['event'].set()
        self.until(lambda:not self.bus.open and self.agent.confirm_open==0,'both calls to end')
        self.scan();self.assertEqual((self.sub()['confirmed'],self.sub()['pending']),(1,0))


class OpenCalls(Confirms):
    def test_a_backlog_against_a_silent_agent_never_has_more_than_the_bound_open_on_the_instance(self):
        self.assertEqual(fs.CONFIRM_OPEN,16)
        first=self.add(AGENT,'confirms')['id'];second=self.add(OTHER,'confirms')['id']
        for n in range(30):self.put(f'f{n:02}.md',str(n))
        for _ in range(4):self.scan()
        self.assertEqual(len(self.bus.open),16,'the bound is reached, over both subscriptions');self.assertEqual(self.bus.most,16)
        self.assertEqual(len({(e['to'],e['body']['path']) for e in self.bus.made}),16,'no path was called twice')
        self.assertEqual(self.sub(first)['pending']+self.sub(second)['pending'],60,'the rest waits, still pending')
        self.release(self.waiting()[:3])   # three time out
        self.scan()
        self.assertEqual(len(self.bus.open),16,'the next round fills the room they left');self.assertEqual(self.bus.most,16)
        self.assertEqual(self.warnings,[],'waiting for room is not a failure')

    def test_retries_go_round_by_last_attempt_so_a_timed_out_file_is_called_again_behind_sixteen_refused_ones(self):
        self.add(AGENT,'confirms');no=json.dumps({'error':'no'})
        for n in range(18):self.put(f'f{n:02}.md',str(n))
        late=('f16.md','f17.md');calls=lambda path:sum(1 for e in self.bus.made if e['body']['path']==path)
        self.scan();self.assertEqual([calls(p) for p in late],[0,0],'sixteen went, the two late ones wait for room')
        self.release(self.waiting(),no);self.scan()
        self.assertEqual([calls(p) for p in late],[1,1],'never tried, so first')
        for _ in range(2):   # the late two time out, the sixteen are refused again: every later round
            self.release([e for e in self.waiting() if e['body']['path'] in late]);self.release(self.waiting(),no);self.scan()
        self.assertEqual([calls(p) for p in late],[3,3],'each was called again on its turn, not left behind the refused ones')
        counts=[calls(f'f{n:02}.md') for n in range(18)]
        self.assertLessEqual(max(counts)-min(counts),1,f'the room went round all eighteen: {counts}')
        self.assertEqual(self.bus.most,16)

    def test_a_change_that_waits_for_room_leaves_no_record_that_it_may_have_been_delivered(self):
        sub_id=self.add(AGENT,'confirms')['id']
        for n in range(18):self.put(f'f{n:02}.md',str(n))
        self.scan()
        maybe=self.agent.state.load()['maybe'][sub_id]
        self.assertEqual(sorted(maybe),sorted(e['body']['path'] for e in self.bus.made),'only what was really sent')
        self.assertEqual(len(maybe),16);self.assertEqual(self.sub()['sent'],16)


class Subscriptions(Confirms):
    def test_a_bare_agent_target_is_refused_and_the_text_names_both_contracts(self):
        r=self.call(f'sub add {AGENT}').get('error',{});self.assertEqual(r.get('code'),'agent_contract_missing')
        self.assertIn('as rag',r['text']);self.assertIn('confirms',r['text'])
        self.assertEqual(self.call(f'sub add {AGENT} /x/ bigfile').get('error',{}).get('code'),'agent_contract_missing')
        self.assertEqual(self.call('sub list')['subscriptions'],[])

    def test_confirms_with_as_rag_is_refused_in_either_order(self):
        for form in ('confirms as rag vault notes','as rag vault notes confirms'):
            r=self.call(f'sub add {AGENT} {form}');self.assertEqual(r.get('error',{}).get('code'),'invalid_selector',form)
        self.assertEqual(self.call('sub list')['subscriptions'],[])

    def test_confirms_on_a_queue_is_refused_naming_it(self):
        r=self.call(f'sub add {QUEUE} confirms').get('error',{})
        self.assertEqual((r.get('code'),r.get('text')),('invalid_target','`confirms` needs an agent destination.'))
        self.assertEqual(self.call('sub list')['subscriptions'],[])

    def test_confirms_combines_with_a_filter_bigfile_and_replay_false(self):
        self.put('old.md','old');self.scan()
        row=self.add(AGENT,r'/\.md$/ bigfile confirms replay:false')
        self.assertEqual(row['selector'],{'bigfile':True,'confirms':True,'pattern':r'/\.md$/'})
        self.put('new.md','n'*100);self.put('skip.txt','t');self.scan()
        self.assertEqual([e['body']['path'] for e in self.bus.made],['new.md'],'the filter and replay:false hold')
        self.assertEqual(self.bus.made[0]['body']['bigfile']['sha256'],self.sha('n'*100))

    def test_a_bigfile_key_lives_until_this_subscriber_confirms_that_version(self):
        self.agent=self.make({'max_file_size':'64B','delete_pct':100});self.put('keep.txt','k')
        self.add(AGENT,r'/big/ bigfile confirms');self.put('big.md','n'*100);self.scan()
        key=(base.NAME,self.sha('n'*100));self.assertIn(key,self.bus.files)
        self.answer('big.md',json.dumps({'error':'not yet'}))
        (Path(self.root)/'big.md').unlink();self.scan()   # the file is gone; the delete goes, unconfirmed
        self.assertIn(key,self.bus.files,'an unconfirmed subscriber may still fetch it')
        self.answer('big.md',OK);self.scan()
        self.assertNotIn(key,self.bus.files,'the delete is confirmed: nothing needs the key')

    def test_an_answer_for_a_deleted_subscription_is_dropped_and_a_new_one_starts_over(self):
        old=self.add(AGENT,'confirms')['id'];self.put('a.md','one');self.scan()
        self.assertEqual(self.call(f'sub delete {old}'),{'deleted':True})
        new=self.add(AGENT,'confirms')['id'];self.assertNotEqual(old,new)
        self.scan();self.assertEqual(len(self.bus.made),2,'the new subscription sends its own call')
        first,second=self.bus.made
        first['reply']=OK;first['event'].set();self.until(lambda:first not in self.bus.open and self.agent.confirm_open==1,'the old call to end')
        self.scan()
        self.assertEqual((self.sub(new)['confirmed'],self.sub(new)['pending']),(0,1),'the old subscription\'s ok confirms nothing for the new one')
        self.assertNotIn(old,self.agent.state.load()['marks'])
        self.assertFalse([k for k in self.agent.confirms if k[0]==old],'the old slot is gone')
        self.release([second],OK);self.scan()
        self.assertEqual((self.sub(new)['confirmed'],self.sub(new)['pending']),(1,0))

    def test_an_answer_does_not_count_once_the_subscription_no_longer_has_confirms(self):
        sub_id=self.add(AGENT,'confirms')['id'];self.put('a.md','one');self.scan()
        data=self.agent.state.load();data['subs'][sub_id]['selector']={};self.agent.state.save(data)
        self.answer('a.md',OK);self.scan()
        self.assertEqual(self.agent.state.load()['marks'][sub_id],{},'nothing was confirmed')
        self.assertIn('agent_contract_missing',self.warnings)


class Threads(Confirms):
    def test_a_call_thread_writes_its_slot_and_never_the_state(self):
        self.add(AGENT,'confirms');self.put('a.md','one');self.scan()
        touched=[];state=self.agent.state
        for name in ('load','save','hold'):
            real=getattr(state,name)
            setattr(state,name,lambda *a,_real=real,_name=name,**k:(touched.append((threading.current_thread().name,_name)),_real(*a,**k))[1])
        self.answer('a.md',OK)
        self.assertEqual([t for t in touched if t[0]=='filescan-confirm'],[],'the answer read and wrote no state: the round records it')
        self.assertEqual(self.sub()['pending'],1);self.scan();self.assertEqual(self.sub()['pending'],0)
        self.assertIn('save',{name for _,name in touched},'the round did write it')

    def test_an_ok_asks_for_a_round_at_once_and_a_refusal_or_silence_does_not(self):
        kicks=[];self.agent.kick=lambda:kicks.append(1)
        self.add(AGENT,'confirms');kicks.clear()
        self.put('a.md','one');self.put('b.md','two');self.put('c.md','three');self.scan();kicks.clear()
        self.answer('a.md',json.dumps({'error':'no'}));self.answer('b.md',None);self.assertEqual(kicks,[])
        self.answer('c.md',OK);self.until(lambda:kicks,'the ok to ask for a round');self.assertEqual(kicks,[1])

    def test_a_call_whose_thread_cannot_start_gives_back_its_slot_and_room_and_goes_on_the_next_round(self):
        sub_id=self.add(AGENT,'confirms')['id'];self.put('a.md','one');start=threading.Thread.start
        def none(thread):
            if thread.name=='filescan-confirm':raise RuntimeError("can't start new thread")
            start(thread)
        with patch.object(threading.Thread,'start',none):self.scan()
        self.assertEqual(self.bus.made,[]);self.assertEqual(self.agent.confirm_open,0,'the room is given back')
        self.assertEqual(self.agent.confirms,{},'and the slot');self.assertEqual(self.warnings,['confirm_unstarted'])
        row=self.sub();self.assertEqual((row['sent'],row['pending']),(0,1));self.assertEqual(self.agent.state.load()['maybe'][sub_id],{},'nothing was sent')
        self.assertEqual([delay for delay,_ in self.timers],[60.0],'the retry round is asked for')
        self.scan();self.assertEqual([e['body']['path'] for e in self.bus.made],['a.md'],'the path is called on the next round')
        self.assertEqual(self.agent.confirm_open,1)

    def test_a_retry_timer_that_cannot_start_is_not_left_set(self):
        self.add(AGENT,'confirms');self.put('a.md','one');self.scan()
        def none(delay,run):raise RuntimeError("can't start new thread")
        fake,self.agent.after=self.agent.after,none
        self.answer('a.md',json.dumps({'error':'no'}));self.assertEqual(self.timers,[])
        self.agent.after=fake;self.scan();self.answer('a.md',json.dumps({'error':'no'}))
        self.assertEqual([delay for delay,_ in self.timers],[60.0],'the next failure sets it')

    def test_open_calls_are_matched_to_the_state_under_the_rounds_hold(self):
        self.add(AGENT,'confirms');self.put('a.md','one');self.scan();held=[];trim=self.agent._trim_confirms
        def watched(state):held.append(self.agent.state._thread_lock.locked());return trim(state)
        self.agent._trim_confirms=watched;self.scan();self.assertEqual(held,[True])

    def test_an_answer_to_a_rename_counts_only_for_the_same_old_path(self):
        same=fs.FileScan._confirm_same;h=self.sha('one')
        self.assertTrue(same(('rename',h,'a.md'),('rename',h,'a.md')))
        self.assertFalse(same(('rename',h,'a.md'),('rename',h,'c.md')),'the same content, renamed from another path')
        self.assertFalse(same(('rename',h,'a.md'),('create',h,None)),'or made another way')
        self.assertTrue(same(('create',h,None),('change',h,None)),'a create and a change of one hash are one version')

    def test_call_threads_are_daemons_so_a_stop_never_waits_for_them(self):
        self.add(AGENT,'confirms');self.put('a.md','one');self.scan()
        mine=[t for t in threading.enumerate() if t.name=='filescan-confirm']
        self.assertTrue(mine);self.assertTrue(all(t.daemon for t in mine))


class Retry(Confirms):
    """A change left with no call open and no ok gets one more round 60 s later: one timer for the instance."""
    NO=json.dumps({'error':'no'})

    def setUp(self):
        super().setUp();self.kicks=[];self.agent.kick=lambda:self.kicks.append(1)
        self.add(AGENT,'confirms');self.kicks.clear()

    def test_a_refusal_asks_for_one_round_sixty_seconds_later_and_none_before(self):
        self.put('a.md','one');self.scan();self.kicks.clear();self.assertEqual(self.timers,[],'a call is open: it will ask when it ends')
        self.answer('a.md',self.NO)
        self.assertEqual([delay for delay,_ in self.timers],[60.0],'one timer, sixty seconds');self.assertEqual(self.kicks,[],'no round before it')
        self.assertEqual(len(self.bus.made),1,'and no call before it')
        self.timers[0][1]();self.assertEqual(self.kicks,[1],'one round when it fires')
        self.agent.tick();self.assertEqual(len(self.bus.made),2,'that round sends the change again')

    def test_no_answer_asks_for_the_same_round(self):
        self.put('a.md','one');self.scan();self.kicks.clear();self.answer('a.md',None)
        self.assertEqual([delay for delay,_ in self.timers],[60.0]);self.assertEqual(self.kicks,[])

    def test_an_ok_asks_for_a_round_at_once_and_sets_no_timer(self):
        self.put('a.md','one');self.scan();self.kicks.clear();self.answer('a.md',OK)
        self.until(lambda:self.kicks,'the ok to ask for a round');self.assertEqual(self.timers,[])

    def test_one_timer_for_the_instance_however_many_changes_fail_and_it_is_never_moved(self):
        for n in range(5):self.put(f'f{n}.md',str(n))
        self.scan();self.release(self.waiting(),self.NO)
        self.assertEqual(len(self.timers),1,'five refusals, one timer')
        self.scan();self.release(self.waiting(),self.NO);self.assertEqual(len(self.timers),1,'a round before it fires sets no second one')
        self.kicks.clear();self.timers[0][1]();self.agent.tick();self.release(self.waiting(),self.NO)
        self.assertEqual([delay for delay,_ in self.timers],[60.0,60.0],'once fired, the next failure sets the next');self.assertEqual(self.kicks,[1])

    def test_a_backlog_with_calls_open_sets_no_timer_until_they_end_unanswered(self):
        for n in range(18):self.put(f'f{n:02}.md',str(n))
        self.scan();self.assertEqual(len(self.bus.open),16);self.assertEqual(self.timers,[],'the open calls will ask when they end')
        self.release(self.waiting());self.assertEqual(len(self.timers),1)

    def test_a_change_whose_message_cannot_be_built_asks_for_the_round_with_no_call_open(self):
        self.put('a.md','one');body=self.agent._body
        def broken(row,key,action,record):raise OSError('the file changed since it was scanned')
        self.agent._body=broken;self.scan()
        self.assertEqual(self.bus.made,[]);self.assertEqual([delay for delay,_ in self.timers],[60.0],'nothing is open to ask later, so the round asks')
        self.assertEqual(self.kicks,[],'never at once')
        self.agent._body=body;self.timers[0][1]();self.agent.tick();self.assertEqual(len(self.bus.made),1)

    def test_a_target_that_is_no_longer_admitted_asks_for_the_round_though_no_call_was_made(self):
        self.put('a.md','one');self.bus.allow[('#me@n.test',AGENT)]=False;self.scan()
        self.assertEqual(self.bus.made,[]);self.assertEqual(self.sub()['pending'],1)
        self.assertEqual([delay for delay,_ in self.timers],[60.0]);self.assertEqual(self.kicks,[],'never at once')
        self.bus.allow.clear();self.timers[0][1]();self.agent.tick();self.assertEqual(len(self.bus.made),1,'admitted again: the retry round calls it')

    def test_a_target_not_admitted_warns_once_over_many_retry_rounds_and_once_more_when_refused_again(self):
        self.put('a.md','one');self.bus.allow[('#me@n.test',AGENT)]=False
        for _ in range(5):self.scan()
        self.assertEqual(len(self.warnings),1,self.warnings);code=self.warnings[0];self.assertTrue(code.startswith('admission_'),code)
        self.assertEqual(self.sub()['dropped'],5,'each round still counts it');self.assertEqual(len(self.timers),1,'and the retry keeps running')
        self.bus.allow.clear();self.scan();self.assertEqual(len(self.bus.made),1,'admitted again: delivery resumes by itself')
        self.answer('a.md',None);self.bus.allow[('#me@n.test',AGENT)]=False
        for _ in range(3):self.scan()
        self.assertEqual(self.warnings.count(code),2,'refused again after being admitted: one new warning')

    def test_a_queue_row_not_admitted_warns_every_round_as_before(self):
        self.call(f"sub delete {self.sub()['id']}");self.bus.kinds[QUEUE]='queue';self.add(QUEUE)
        self.put('a.md','one');self.bus.allow[('#me@n.test',QUEUE)]=False
        for _ in range(3):self.scan()
        self.assertEqual(len([w for w in self.warnings if w.startswith('admission_')]),3)

    def test_a_round_that_leaves_nothing_pending_or_has_no_confirms_row_sets_no_timer(self):
        self.put('a.md','one');self.scan();self.answer('a.md',OK);self.scan();self.assertEqual(self.sub()['pending'],0)
        self.call(f"sub delete {self.sub()['id']}");self.bus.kinds[QUEUE]='queue';self.add(QUEUE)
        self.bus.allow[('#me@n.test',QUEUE)]=False;self.put('b.md','two');self.scan()
        self.assertEqual(self.timers,[],'the retry round is a `confirms` row\'s only')

    def test_an_answer_for_a_deleted_subscription_still_asks_so_a_new_one_never_waits_for_an_event(self):
        self.put('a.md','one');self.scan();sub_id=self.sub()['id']
        self.call(f'sub delete {sub_id}');self.add(AGENT,'confirms');self.scan();self.kicks.clear();self.timers.clear()
        old=self.bus.made[0];self.assertEqual(len(self.waiting('a.md')),2,'the new subscription has its own call');self.release([old],OK)
        self.assertEqual(self.kicks,[],'a dropped ok starts no round');self.assertEqual([delay for delay,_ in self.timers],[60.0])

    def test_the_real_timer_is_a_daemon_thread_and_waits_before_it_runs(self):
        ran=threading.Event();fs._after(30.0,ran.set)
        mine=[t for t in threading.enumerate() if t.name=='filescan-confirm-retry']
        self.assertEqual(len(mine),1);self.assertTrue(mine[0].daemon);self.assertFalse(ran.wait(0.05),'not before its delay')
        mine[0].cancel()
        done=threading.Event();fs._after(0.01,done.set);self.assertTrue(done.wait(2))


if __name__=='__main__':
    import unittest
    unittest.main()
