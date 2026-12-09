"""Bulk upsert: many records from one JSONL bigfile, embedded by one #voyage batch job, stored later, each head last.

Accept checks every record as upsert does, notes each record's head revision, asks #voyage for one batch-embed of
every chunk and keeps the job in #rag's own KV. The kept process polls #voyage between messages; when the batch ends
it reads the result pages and stores each record through upsert with its vectors supplied. A record whose head
changed since accept is skipped; one with any missing vector is not stored and its prior version stays.
"""
import hashlib
import json
import secrets
import time

from chunks import extract
from rules import RagError,NamedRefusal,Unknown,CHUNK_MAX,LARGE_MAX,dumps,parse

JOBS_KEY='bulk-jobs'          # {"jobs": [unfinished names], "finished": {name: end time}}; KV holds objects only
KEEP=7*86400                  # a finished job answers bulk_get this long, as batch results do, then the poll removes it
JOB_MAX=448<<10               # one job, records included, in one KV value (512 KiB)
LINE_FIELDS={'id','data','mime-type','key1','key2','source','content_hash'}
RUNNING,DONE,FAILED='running','done','failed'
CHANGED='skipped: changed since accepted'
DELETED='skipped: deleted since accepted'


def job_key(name):return 'bulk-job-'+name


class Bulk:
    def __init__(self,core,now=time.time):self.core=core;self.now=now

    @property
    def kv(self):return self.core.catalogue.kv

    # --- accept --------------------------------------------------------------------------------------------------

    def accept(self,v,repo,caller):
        """Check every record, note each head, start one #voyage batch and answer the job's first state."""
        core=self.core;ref=v['bigfile']
        if repo.prompt('get',v['tableName']) is None:
            raise RagError(f'classification prompts are not configured for table {v["tableName"]!r}; set them with method prompts, action set')
        raw=core.backend.bigfile(ref['record'],ref['name'],LARGE_MAX,core.caller)
        if len(raw)!=ref['size'] or hashlib.sha256(raw).hexdigest()!=ref['sha256']:
            raise NamedRefusal('bigfile_mismatch','the bigfile is not the referenced version; send it again')
        try:lines=[line for line in raw.decode('utf-8').split('\n') if line.strip()]
        except UnicodeDecodeError:raise RagError('bigfile is not UTF-8 text') from None
        if not lines:raise RagError('the bigfile holds no records')
        records,texts,seen=[],[],set()
        for number,line in enumerate(lines,1):
            try:row=json.loads(line)
            except ValueError:raise RagError(f'line {number} is not a JSON object') from None
            if not isinstance(row,dict) or set(row)-LINE_FIELDS:
                raise RagError(f'line {number}: a record takes only id, data, mime-type, key1, key2, source and content_hash')
            try:
                record=parse(dumps({**row,'method':'upsert','namespace':v['namespace'],'tableName':v['tableName']}))
                source,chunks=extract(record)
                if len(chunks)<=CHUNK_MAX:core.preflight(record,repo,source,chunks)
            except RagError as error:raise RagError(f'line {number}: {error}') from None
            if record['id'] in seen:raise RagError(f'line {number}: id {record["id"]!r} appears twice')
            if len(chunks)>CHUNK_MAX:raise RagError(f'line {number}: record is over {CHUNK_MAX} chunks; send it with upsert')
            seen.add(record['id'])
            records.append({'record':{k:record[k] for k in LINE_FIELDS|{'namespace','tableName'} if k in record},
                            'first':len(texts),'chunks':len(chunks),'head':self.head(record,repo)})
            texts.extend(chunks)
        name='bulk-'+secrets.token_hex(8)
        job={'job':name,'caller':caller,'namespace':v['namespace'],'tableName':v['tableName'],'state':RUNNING,
             'voyage':None,'records':records,'next':0,'outcomes':{},'created':int(self.now())}
        if len(dumps(job).encode())>JOB_MAX:raise RagError(f'the records exceed {JOB_MAX} bytes for one bulk job; split the file')
        # The job is kept before the paid call, so a started batch is never left without its records.
        self.save(job);self.index(add=name)
        request={'method':'batch-embed','texts':texts,'model':core.cfg['embedding_model'],'input_type':'document',
                 'output_dimension':core.cfg['dimensions']}
        try:started=core.backend.batch(request)
        except Unknown:
            job.update(state=FAILED,error='the #voyage batch outcome is unknown; nothing will be stored')
            self.finish(job);raise
        except RagError as error:
            job.update(state=FAILED,error=str(error));self.finish(job);raise
        if not isinstance(started,dict) or not isinstance(started.get('job'),str):
            job.update(state=FAILED,error='invalid #voyage batch answer');self.finish(job)
            raise RagError('invalid #voyage batch answer')
        job['voyage']=started['job'];self.save(job)
        return self.state(job)

    def head(self,record,repo):
        """The record's head revision, or None when it has none: what accept saw, compared again at store."""
        try:point=repo.qdrant('GET','/points/'+repo.point_id(record)+'?with_vector=false')
        except RagError as error:
            if getattr(error,'missing',False):return None
            raise
        payload=(point or {}).get('payload') or {}
        return payload.get('_rag_rev') if payload.get('_rag_kind')=='head' else None

    # --- read ----------------------------------------------------------------------------------------------------

    def get(self,name,caller):
        job=self.kv.get(job_key(name)) if isinstance(name,str) and name.startswith('bulk-') else None
        if job is None or job.get('caller')!=caller or self.expired(job):raise NamedRefusal('not_found',f'no bulk job {name} of yours')
        return self.state(job)

    @staticmethod
    def state(job):
        """The job without its records' text: counts, and each finished record's outcome."""
        out={'job':job['job'],'state':job['state'],'records':len(job['records']),'stored':sum(o=='stored' for o in job['outcomes'].values())}
        if job['outcomes']:out['outcomes']=job['outcomes']
        if job.get('error'):out['error']=job['error']
        return out

    # --- poll and store ------------------------------------------------------------------------------------------

    def pending(self):
        return list((self.kv.get(JOBS_KEY) or {}).get('jobs') or [])

    def expired(self,job):
        """A finished job past its week: refused at once, before the poll removes it."""
        return job['state']!=RUNNING and type(job.get('finished')) is int and self.now()-job['finished']>KEEP

    def forget(self,v,repo=None):
        """A delete v is about to run: every pending record it removes is marked, first and durably, so the job never
        brings it back (a head absent at both ends cannot tell this). Marked: a record the delete's own filter matches
        as the job holds it, and one whose live head the delete removes, keys as stored now. With repo None
        (drop_namespace) every pending record of the namespace."""
        def matches(fields):
            if 'id' in v:return fields.get('id')==v['id']
            return all(fields.get(k)==v[k] for k in ('key1','key2') if k in v)
        for name in self.pending():
            job=self.kv.get(job_key(name))
            if job is None or job['state']!=RUNNING or job['namespace']!=v['namespace']:continue
            if repo is not None and 'tableName' in v and job['tableName']!=v['tableName']:continue
            gone=set(job.get('deleted') or [])
            hit=set()
            for entry in job['records'][job['next']:]:
                record=entry['record']
                if record['id'] in gone:continue
                if repo is None or matches(record):
                    hit.add(record['id']);continue
                if 'id' in v:continue   # an exact-ID delete removes that ID only: no other record is read
                point=repo.qdrant('GET','/points/'+repo.point_id(record))   # None when absent, as delete reads it
                payload=(point or {}).get('payload') or {}
                if payload.get('_rag_kind')=='head' and matches(payload):hit.add(record['id'])
            if hit:
                job['deleted']=sorted(gone|hit);self.save(job)

    def tick(self):
        """Two independent passes, called between messages, never during one: remove finished jobs past their week,
        then store the jobs whose batch ended. A failure in either never skips the other; the first is raised after."""
        failure=None
        for step in (self.prune,self.advance):
            try:step()
            except Exception as error:failure=failure or error
        if failure is not None:raise failure

    def advance(self):
        """One pass over the unfinished jobs: store those whose batch ended."""
        for name in self.pending():
            job=self.kv.get(job_key(name))
            if job is None:
                self.index(remove=name);continue
            if job['state']!=RUNNING:
                # Finished, then stopped before the index said so: its week is stamped on the job too, as finish() does,
                # so bulk_get refuses it once the week ends even before the prune.
                if type(job.get('finished')) is not int:
                    job['finished']=int(self.now());self.save(job)
                self.index(remove=name,finished=job['finished']);continue
            if job['voyage'] is None:
                # Kept, then the process stopped before #voyage answered: the batch may run, but it is not ours to read.
                job.update(state=FAILED,error='stopped before #voyage named its batch; nothing was stored')
                self.finish(job);continue
            self.poll(job)

    def prune(self):
        """Each finished job past its week loses its key, records and outcomes, then its index entry. A job still
        running is never in the finished list."""
        finished=dict((self.kv.get(JOBS_KEY) or {}).get('finished') or {})
        failure=None
        for name,at in sorted(finished.items()):
            if self.now()-at<=KEEP:continue
            # The index entry goes only after its key: a failed delete stays listed, and the next tick tries again.
            try:
                self.kv.delete(job_key(name))
                self.index(forget=name)
            except Exception as error:failure=failure or error
        if failure is not None:raise failure

    def poll(self,job):
        backend=self.core.backend
        latest=backend.batch({'method':'batch-get','job':job['voyage']})
        state=latest.get('state') if isinstance(latest,dict) else None
        if state=='running':return
        if state!='done' or not latest.get('pages'):
            job.update(state=FAILED,error=f'the #voyage batch ended {state or "unreadable"}; nothing was stored')
            self.finish(job);return
        vectors={}
        for page in range(1,latest['pages']+1):
            answer=backend.batch({'method':'batch-get','job':job['voyage'],'page':page})
            for item in answer.get('results') or []:
                if isinstance(item,dict) and item.get('outcome')=='done' and type(item.get('item')) is int:
                    vectors[item['item']]=item.get('answer')
        self.store(job,vectors)

    def store(self,job,vectors):
        """Each record in order, through upsert with its vectors; the job notes its place after each one."""
        while job['next']<len(job['records']):
            entry=job['records'][job['next']];record=entry['record']
            wanted=[vectors.get(i) for i in range(entry['first'],entry['first']+entry['chunks'])]
            if record['id'] in (job.get('deleted') or []):job['outcomes'][record['id']]=DELETED
            else:job['outcomes'][record['id']]=self.one(record,entry['head'],wanted)
            job['next']+=1
            self.save(job)
        job['state']=DONE
        self.finish(job)

    def one(self,record,head,wanted):
        if any(vec is None for vec in wanted):return 'not stored: a vector is missing; prior record unchanged'
        core=self.core
        try:
            repo=core.catalogue.bind(record['namespace'],core.cache,record['tableName'])
            if self.head(record,repo)!=head:return CHANGED
            core.run({**record,'method':'upsert','embeddings':wanted})
            return 'stored'
        except Unknown as error:return 'unknown: '+str(error)
        except RagError as error:return 'not stored: '+str(error)

    # --- KV ------------------------------------------------------------------------------------------------------

    def save(self,job):self.kv.set(job_key(job['job']),job)

    def finish(self,job):
        # The records' text is dropped once the job ends: only the outcomes are kept, for a week.
        job['records']=[{'record':{'id':e['record']['id']},'first':e['first'],'chunks':e['chunks'],'head':None} for e in job['records']]
        job['finished']=int(self.now())
        self.save(job);self.index(remove=job['job'],finished=job['finished'])

    def index(self,add=None,remove=None,finished=None,forget=None):
        """The one index: add or remove an unfinished job, note one finished at a time, or forget a pruned one."""
        held=self.kv.get(JOBS_KEY) or {}
        names=[n for n in held.get('jobs') or [] if n!=remove]
        if add and add not in names:names.append(add)
        done={n:t for n,t in (held.get('finished') or {}).items() if n!=forget}
        if remove and finished is not None:done[remove]=finished
        self.kv.set(JOBS_KEY,{'jobs':names,'finished':done})
