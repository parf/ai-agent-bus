"""bulk_upsert: records from a JSONL bigfile, one #voyage batch job, stored head-last when the batch ends."""
from copy import deepcopy
import json
from pathlib import Path
import sys
import unittest

HERE=Path(__file__).resolve().parent
ROOT=HERE.parents[2]
sys.path[:0]=[str(HERE),str(ROOT/'src/clients/python'),str(ROOT/'src/agents/shared')]
from rules import *
from core import Core
from bulk import JOBS_KEY,CHANGED,DELETED,job_key
from chunks import extract
from rules import point_id
import rag
from test_rag import CFG,PROMPT,KV
from test_large import LargeStore

CALLER='#alice@node'


class Voyage(LargeStore):
    """#voyage's batch methods as it answers them: a job state, then result pages of {item, outcome, answer}."""
    def __init__(self,dimensions=2):
        super().__init__(dimensions);self.batches=[];self.state='running';self.drop=set();self.page_size=2;self.refuse=None
    def batch(self,request):
        self.paid.append(('batch',deepcopy(request)))
        if request['method']=='batch-embed':
            if self.refuse:raise self.refuse
            self.batches.append(request['texts'])
            return {'job':'batch-00000000000000aa','seq':1,'state':'running','items':len(request['texts'])}
        texts=self.batches[-1]
        items=[{'item':i,'outcome':'dropped'} if i in self.drop else {'item':i,'outcome':'done','answer':[.75,.25]} for i in range(len(texts))]
        pages=[items[i:i+self.page_size] for i in range(0,len(items),self.page_size)]
        state={'job':request['job'],'seq':2,'state':self.state}
        if self.state=='done':state['pages']=len(pages)
        if 'page' in request:state['results']=pages[request['page']-1]
        return state


class StrictKV(KV):
    """The daemon's JSON KV contract (core/kv.go): a value is one JSON object, never a list or a scalar."""
    def set(self,k,v):
        if not isinstance(v,dict):raise RagError('KV JSON value must be an object')
        super().set(k,v)


def jsonl(*records):
    return '\n'.join(json.dumps(r) for r in records)+'\n'


class Bulk(unittest.TestCase):
    def setUp(self):
        self.store=Voyage();self.kv=StrictKV();self.app=Core(CFG,self.store,self.kv)
        self.app.cache.set('team','notes',PROMPT)
    def call(self,**v):
        return self.app.run(parse(dumps({'namespace':'team','tableName':'notes',**v})),{'from':CALLER})
    def job(self,name):
        return self.app.run(parse(dumps({'method':'bulk_get','job':name})),{'from':CALLER})
    def bulk(self,*records):
        ref=self.store.put_file(jsonl(*records),record='#alice@node',name='notes.jsonl')
        return self.call(method='bulk_upsert',bigfile=ref)
    def record(self,id,data='Tea is a drink.'):
        return {'id':id,'data':data,'source':f'notes/{id}.md'}
    def heads(self):
        return {p['payload']['id']:p['payload'] for p in self.store.points.values() if p['payload'].get('_rag_kind')=='head'}

    def test_accept_checks_records_starts_one_batch_and_stores_each_head_last_when_it_ends(self):
        state=self.bulk(self.record('tea'),self.record('coffee','Coffee is a drink too.'))
        self.assertEqual(state,{'job':state['job'],'state':'running','records':2,'stored':0})
        embed=[r for t,r in self.store.paid if t=='batch']
        self.assertEqual(len(embed),1)
        self.assertEqual({k:v for k,v in embed[0].items() if k!='texts'},
                         {'method':'batch-embed','model':'voyage-3.5','input_type':'document','output_dimension':2})
        self.assertEqual(self.kv.values[JOBS_KEY],{'jobs':[state['job']],'finished':{}})
        self.assertEqual(self.heads(),{},'nothing is stored at accept')
        self.app.bulk.tick()
        self.assertEqual(self.heads(),{},'a running batch stores nothing')
        self.store.state='done';self.app.bulk.tick()
        done=self.job(state['job'])
        self.assertEqual(done,{'job':state['job'],'state':'done','records':2,'stored':2,'outcomes':{'tea':'stored','coffee':'stored'}})
        self.assertEqual(set(self.heads()),{'tea','coffee'})
        self.assertEqual(self.call(method='get',id='tea')['embeddings'],[[.75,.25]])
        self.assertEqual([t for t,_ in self.store.paid].count('voyage'),0,'no live embed: the vectors came from the batch')
        self.assertEqual(self.kv.values[JOBS_KEY]['jobs'],[])
        self.assertEqual(list(self.kv.values[JOBS_KEY]['finished']),[state['job']])
        self.assertNotIn('data',json.dumps(self.kv.values[job_key(state['job'])]),'record text is dropped when the job ends')
        self.app.bulk.tick()
        self.assertEqual(len([r for t,r in self.store.paid if t=='batch' and r['method']=='batch-get']),3,'a finished job is never polled again')

    def test_a_record_changed_since_accept_is_skipped_and_its_newer_version_kept(self):
        self.call(method='upsert',**self.record('tea','Old tea.'))
        state=self.bulk(self.record('tea'),self.record('coffee'))
        self.call(method='upsert',**self.record('tea','Newer tea, written meanwhile.'))
        self.store.state='done';self.app.bulk.tick()
        self.assertEqual(self.job(state['job'])['outcomes'],{'tea':CHANGED,'coffee':'stored'})
        self.assertEqual(self.call(method='get',id='tea')['data'],'Newer tea, written meanwhile.')

    def test_a_missing_vector_keeps_the_prior_record_and_a_failed_batch_stores_nothing(self):
        self.call(method='upsert',**self.record('tea','Old tea.'))
        state=self.bulk(self.record('tea'),self.record('coffee'))
        self.store.drop={0};self.store.state='done';self.app.bulk.tick()
        outcomes=self.job(state['job'])['outcomes']
        self.assertTrue(outcomes['tea'].startswith('not stored: a vector is missing'))
        self.assertEqual(outcomes['coffee'],'stored')
        self.assertEqual(self.call(method='get',id='tea')['data'],'Old tea.')
        state=self.bulk(self.record('milk'))
        self.store.state='interrupted';self.app.bulk.tick()
        failed=self.job(state['job'])
        self.assertEqual((failed['state'],failed['stored']),('failed',0))
        self.assertNotIn('milk',self.heads())

    def test_a_restart_resumes_from_the_next_record_and_never_stores_one_twice(self):
        state=self.bulk(self.record('tea'),self.record('coffee'),self.record('milk'))
        job=self.kv.values[job_key(state['job'])]
        stored=[]
        original=self.app.run
        def run(request,envelope=None):
            if request['method']=='upsert':
                stored.append(request['id'])
                if request['id']=='coffee' and '|restart|' not in stored:raise SystemExit('process stopped')
            return original(request,envelope)
        self.app.run=run
        self.store.state='done'
        with self.assertRaises(SystemExit):self.app.bulk.tick()
        self.app=Core(CFG,self.store,self.kv);self.app.cache.set('team','notes',PROMPT)
        self.app.run=run;stored.append('|restart|')
        self.app.bulk.tick()
        self.assertEqual(stored,['tea','coffee','|restart|','coffee','milk'])
        self.assertEqual(self.job(state['job'])['stored'],3)

    def test_bad_lines_and_files_are_refused_before_the_paid_batch(self):
        bad=[(jsonl(self.record('tea'),self.record('tea')),"line 2: id 'tea' appears twice"),
             ('{"id":"x"\n','line 1 is not a JSON object'),
             (jsonl({**self.record('x'),'embeddings':[[1,0]]}),'line 1: a record takes only id, data, mime-type, key1, key2, source and content_hash'),
             (jsonl({'id':'x','data':'no source'}),None),
             ('\n\n','the bigfile holds no records')]
        for text,error in bad:
            ref=self.store.put_file(text,record='#alice@node',name='bad.jsonl')
            with self.subTest(text=text[:30]),self.assertRaises(RagError) as raised:self.call(method='bulk_upsert',bigfile=ref)
            if error:self.assertIn(error,str(raised.exception))
        ref=self.store.put_file(jsonl(self.record('tea')),record='#alice@node',name='x.jsonl')
        with self.assertRaises(NamedRefusal):self.call(method='bulk_upsert',bigfile={**ref,'sha256':'0'*64})
        self.assertEqual([t for t,_ in self.store.paid if t=='batch'],[])

    def test_a_record_ordinary_upsert_would_refuse_is_refused_before_the_paid_batch(self):
        cfg={**CFG,'dimensions':2048}
        self.store=Voyage(2048);self.app=Core(cfg,self.store,self.kv);self.app.cache.set('team','notes',PROMPT)
        data='\n\n'.join(f'Paragraph {n} '+'word '*700 for n in range(6))
        _,chunks=extract({'data':data,'mime-type':'text/plain'})
        self.assertGreater(len(chunks)*2048,SCALARS_MAX)
        with self.assertRaises(RagError) as upsert:self.call(method='upsert',**self.record('big',data))
        with self.assertRaises(RagError) as bulk:self.bulk(self.record('tea'),self.record('big',data))
        self.assertEqual(str(bulk.exception),'line 2: '+str(upsert.exception))
        self.assertEqual([t for t,_ in self.store.paid if t in ('batch','voyage','ai')],[],'nothing was paid for')

    def test_a_delete_after_accept_wins_even_when_the_record_did_not_exist_at_accept(self):
        state=self.bulk(self.record('tea'),self.record('coffee'))
        self.call(method='upsert',**self.record('tea','Tea written meanwhile.'))
        self.call(method='delete',id='tea')
        self.assertNotIn('tea',self.heads())
        with self.assertRaises(NamedRefusal):self.call(method='delete',id='coffee')   # absent now, and still meant
        self.store.state='done';self.app.bulk.tick()
        self.assertEqual(self.job(state['job'])['outcomes'],{'tea':DELETED,'coffee':DELETED})
        self.assertEqual(self.heads(),{},'nothing deleted came back')

    def test_the_bigfile_is_checked_for_the_caller_who_starts_the_job(self):
        self.bulk(self.record('tea'))
        self.assertEqual(self.store.callers,[CALLER])

    def test_an_exact_id_delete_reads_no_other_pending_record(self):
        state=self.bulk(self.record('tea'),self.record('coffee'),self.record('milk'))
        self.call(method='upsert',**self.record('tea','Tea written meanwhile.'))
        others={point_id({'namespace':'team','tableName':'notes','id':i}) for i in ('coffee','milk')}
        read=[]
        def refuse(verb,path,body):
            wanted={i for m in (body or {}).get('filter',{}).get('must',[]) if 'has_id' in m for i in m['has_id']}
            if wanted&others:read.append(wanted&others);return RagError('qdrant refused the request')
            return False
        self.store.fail=refuse
        try:self.call(method='delete',id='tea')
        except RagError as error:self.fail(f'an unrelated pending record aborted the delete: {error}')
        finally:self.store.fail=None
        self.assertEqual(read,[],'no other pending record was read, so none can abort the delete')
        self.store.state='done';self.app.bulk.tick()
        self.assertEqual(self.job(state['job'])['outcomes'],{'tea':DELETED,'coffee':'stored','milk':'stored'})

    def test_a_filtered_delete_marks_only_the_records_it_removes(self):
        keep,remove={**self.record('keep'),'key1':'keep'},{**self.record('gone'),'key1':'remove'}
        written={**self.record('moved','Written meanwhile.'),'key1':'remove'}
        state=self.bulk(keep,remove,{**self.record('moved'),'key1':'keep'})
        self.call(method='upsert',**written)
        self.call(method='delete',all=True,key1='remove')
        self.store.state='done';self.app.bulk.tick()
        self.assertEqual(self.job(state['job'])['outcomes'],
                         {'keep':'stored','gone':DELETED,'moved':DELETED},
                         'its filter as the job holds it, and a live head it removed, and nothing else')
        self.assertEqual(set(self.heads()),{'keep'})

    def test_every_kv_value_a_job_writes_is_an_object_the_daemon_accepts(self):
        try:
            state=self.bulk(self.record('tea'))
            self.store.state='done';self.app.bulk.tick()
        except RagError as error:
            self.fail(f'the daemon KV contract refused a bulk write: {error}')
        self.assertEqual(self.job(state['job'])['outcomes'],{'tea':'stored'})
        self.assertTrue(all(isinstance(v,dict) for v in self.kv.values.values()))

    def test_a_finished_job_answers_for_a_week_then_the_poll_removes_it(self):
        clock=[1_000_000]
        self.app.bulk.now=lambda:clock[0]
        done=self.bulk(self.record('tea'))['job']
        self.store.state='done';self.app.bulk.tick()
        running=self.bulk(self.record('coffee'))['job']
        self.store.state='running'
        clock[0]+=7*86400
        self.app.bulk.tick()
        try:self.assertEqual(self.job(done)['state'],'done')
        except NamedRefusal:self.fail('a finished job was removed before its week ended')
        clock[0]+=1
        with self.assertRaises(NamedRefusal):self.job(done)   # refused at once, before the poll removes it
        self.assertIn(job_key(done),self.kv.values)
        self.app.bulk.tick()
        self.assertNotIn(job_key(done),self.kv.values)
        self.assertEqual(self.kv.values[JOBS_KEY],{'jobs':[running],'finished':{}})
        self.assertEqual(self.job(running)['state'],'running','a job still running is never removed, however old')
        self.assertIn(job_key(running),self.kv.values)

    def test_a_job_that_stopped_before_its_index_said_finished_is_still_pruned(self):
        clock=[1_000_000]
        self.app.bulk.now=lambda:clock[0]
        name=self.bulk(self.record('tea'))['job']
        job=self.kv.values[job_key(name)]
        self.kv.values[job_key(name)]={**job,'state':'failed','finished':clock[0]}   # saved; the index write never came
        self.app.bulk.tick()
        self.assertEqual(self.kv.values[JOBS_KEY],{'jobs':[],'finished':{name:clock[0]}})
        clock[0]+=7*86400+1
        self.app.bulk.tick()
        self.assertNotIn(job_key(name),self.kv.values)

    def test_a_terminal_job_with_no_end_time_is_stamped_on_the_job_itself(self):
        clock=[1_000_000]
        self.app.bulk.now=lambda:clock[0]
        name=self.bulk(self.record('tea'))['job']
        job=self.kv.values[job_key(name)]
        self.kv.values[job_key(name)]={**job,'state':'failed'}   # terminal, no end time, still listed as running
        self.app.bulk.tick()
        self.assertEqual(self.kv.values[job_key(name)].get('finished'),clock[0])
        clock[0]+=7*86400+1
        with self.assertRaises(NamedRefusal):self.job(name)   # refused before any prune
        self.assertIn(job_key(name),self.kv.values)

    def test_a_refused_poll_of_another_job_never_skips_the_prune_and_a_failed_delete_is_retried(self):
        clock=[1_000_000]
        self.app.bulk.now=lambda:clock[0]
        old=self.bulk(self.record('tea'))['job']
        self.store.state='done';self.app.bulk.tick()
        self.store.state='running';running=self.bulk(self.record('coffee'))['job']
        clock[0]+=7*86400+1
        real=self.store.batch
        def refused(request):
            if request.get('method')=='batch-get':raise RagError('voyage refused the request')
            return real(request)
        self.store.batch=refused
        with self.assertRaises(RagError):self.app.bulk.tick()   # the refusal is still reported
        self.assertNotIn(job_key(old),self.kv.values,'the expired job is pruned despite the refused poll')
        self.assertIn(job_key(running),self.kv.values)
        self.store.batch=real
        # A delete that fails keeps the job listed, and the next tick removes it.
        other=self.bulk(self.record('milk'))['job']
        self.store.state='done';self.app.bulk.tick()
        clock[0]+=7*86400+1
        kv_delete=self.kv.delete
        def failing(key):raise RagError('uncertain KV write')
        self.kv.delete=failing
        with self.assertRaises(RagError):self.app.bulk.tick()
        self.assertIn(other,self.kv.values[JOBS_KEY]['finished'])
        self.kv.delete=kv_delete
        self.app.bulk.tick()
        self.assertNotIn(job_key(other),self.kv.values)
        self.assertNotIn(other,self.kv.values[JOBS_KEY]['finished'])

    def test_only_the_caller_who_started_a_job_reads_it(self):
        state=self.bulk(self.record('tea'))
        with self.assertRaises(NamedRefusal):
            self.app.run(parse(dumps({'method':'bulk_get','job':state['job']})),{'from':'#mallory@node'})
        with self.assertRaises(RagError):parse(dumps({'method':'bulk_get','job':'../x'}))

    def test_a_refused_batch_ends_the_job_failed_and_unindexed(self):
        self.store.refuse=RagError('voyage refused the request: batch-embed needs Configuration batch_max_items')
        with self.assertRaises(RagError):self.bulk(self.record('tea'))
        jobs=[v for k,v in self.kv.values.items() if k.startswith('bulk-job-')]
        self.assertEqual([j['state'] for j in jobs],['failed'])
        self.assertEqual(self.kv.values[JOBS_KEY]['jobs'],[])
        self.assertEqual(list(self.kv.values[JOBS_KEY]['finished']),[jobs[0]['job']],'a failed job is kept its week too')

    def test_voyage_updates_on_rags_inbox_get_no_answer(self):
        self.assertTrue(rag.update('{"job":"batch-00000000000000aa","seq":2,"state":"done","items":1}'))
        for body in ('{"method":"get","job":"x","seq":1,"state":"x"}','hello','{"job":1'):
            self.assertFalse(rag.update(body),body)


if __name__=='__main__':unittest.main()
