"""Only bus calls. Never borrow caller credentials, forward roles or use HTTP."""
import datetime
import re
import time
from agent_bus import CallReply
from agent_bus.errors import BusError,Refusal,InvalidArgument
from agent_bus.storage import BigfileHashMismatch
from rules import BODY_MAX,RagError,Unknown,Refused,Deadline,NamedRefusal,dumps,loads


class Budget:
    def __init__(self,envelope=None,cap=120):
        # The sender's deadline governs; cap is the most this agent allows one call, longer for a large upsert.
        self.end=time.monotonic()+cap
        value=(envelope or {}).get('deadline')
        if value and not value.startswith('0001-'):
            try: stamp=datetime.datetime.fromisoformat(value.replace('Z','+00:00')).timestamp()
            except (ValueError,TypeError):raise RagError('invalid message deadline') from None
            self.end=min(self.end,time.monotonic()+stamp-time.time())
    def left(self,cap):
        remaining=min(cap,self.end-time.monotonic()-.1)
        if remaining<=0:raise Deadline('message deadline reached')
        return remaining


class Blocks:
    def __init__(self,bus,cfg): self.bus=bus;self.cfg=cfg;self.budget=Budget()
    def begin(self,budget): self.budget=budget
    def invoke(self,target,request, *, write=False):
        body=dumps(request)
        if len(body.encode())>BODY_MAX:raise RagError('block request exceeds 1 MiB')
        try:
            message=self.bus.call(self.cfg[target],body,timeout=self.budget.left(10 if target=='qdrant' else 30),topic='rag')
            if not isinstance(message,CallReply):raise RagError(target+' did not answer')
            raw=message.message.body
            if target=='qdrant' and request.get('verb')=='GET' and '/points/' in request.get('path','') and isinstance(raw,str) and raw.startswith('error: 404 '):
                return {'status':'ok','result':None}
            status=re.match(r'error: (4[0-9]{2})(?: |$)',raw) if isinstance(raw,str) else None
            if status and int(status[1]) in (400,401,403,404,405,413,415,422):
                raise Refused(target+' rejected request (HTTP '+status[1]+')')
            role=re.fullmatch(r'error: requires (read|write|admin) role',raw) if isinstance(raw,str) else None
            if target=='qdrant' and role:raise Refused('Qdrant grant missing: requires '+role[1]+' role; grant this agent '+role[1]+' on '+self.cfg['qdrant'])
            if not isinstance(raw,str) or raw.startswith(('error:','unsupported:')):
                # Say why: the block's own answer (a rate limit, a quota, a bad key) is what the caller can act on.
                why=raw.split(':',1)[1].strip()[:200] if isinstance(raw,str) else ''
                raise RagError(target+' refused the request'+(': '+why if why else ''))
            return loads(raw)
        except BusError:
            if write:raise Unknown('storage outcome unknown; repeating the same upsert/delete is safe') from None
            raise RagError(target+' call failed') from None
    def qdrant(self,verb,path,body=None, *, write=False):
        request={'method':'request','verb':verb,'path':'/collections/'+self.cfg['collection']+path}
        if body is not None:request['body']=dumps(body)
        result=self.invoke('qdrant',request,write=write)
        if not isinstance(result,dict) or result.get('status')!='ok' or 'result' not in result:raise RagError('invalid Qdrant response')
        if write and (not isinstance(result['result'],dict) or result['result'].get('status')!='completed'):
            raise Unknown('storage completion unknown; repeating the same upsert/delete is safe')
        return result['result']
    def decide(self,request):return self.invoke('ai',{'method':'decide','body':dumps(request)})
    def embed(self,request):return self.invoke('voyage',{'method':'request','path':'/v1/embeddings','body':dumps(request)})
    def may_read(self,record,caller):
        """This agent downloads as itself, so the caller's right is checked here: a bigfile comes only from the caller's
        own record or one the caller manages, by the daemon's /manages. An allow list that admits the caller is not enough."""
        if not isinstance(caller,str) or not caller.strip():raise NamedRefusal('bigfile_forbidden','a bigfile is read only for an authenticated caller')
        if record.strip().lower()==caller.strip().lower():return
        try:yes=self.bus.manages(caller,record)
        except Refusal as error:
            if error.status!=404:raise RagError('bigfile authority check refused') from None
            yes=False
        except BusError:raise RagError('bigfile authority check failed') from None
        if yes is not True:
            raise NamedRefusal('bigfile_forbidden',f'{record} is neither the caller nor a record the caller manages; put the bigfile on your own record')
    def bigfile(self,record,name,max_size,caller):
        """The bytes of a bigfile on the caller's own record or one it manages (may_read), which its allow list must
        also admit this agent to; checked against the daemon's SHA-256."""
        self.budget.left(10)
        self.may_read(record,caller)
        try:data,_=self.bus.record(record).bigfile.get(name,max_size=max_size)
        except Refusal as error:
            if error.status==404:raise NamedRefusal('bigfile_unavailable','the referenced bigfile is absent or expired; send it again') from None
            if error.status==403:raise NamedRefusal('bigfile_forbidden','this RAG instance is not admitted to '+record+'\'s bigfiles; add this agent to its allow list') from None
            if error.status==413:raise NamedRefusal('bigfile_too_large','the referenced bigfile exceeds 1 MiB') from None
            raise RagError('bigfile download refused') from None
        except InvalidArgument:raise NamedRefusal('bigfile_too_large','the referenced bigfile exceeds 1 MiB') from None
        except BigfileHashMismatch:raise RagError('bigfile download did not match its SHA-256') from None
        except BusError:raise RagError('bigfile download failed') from None
        return data
    def batch(self,request):
        """A #voyage batch method (batch-embed or batch-get), answered as its job state."""
        return self.invoke('voyage',request)
    def rerank(self,request):return self.invoke('voyage',{'method':'request','path':'/v1/rerank','body':dumps(request)})


class OwnKV:
    def __init__(self,bus,budget): self.bus=bus;self.budget=budget
    def get(self,key):
        try:return self.bus._request('GET','/kv',query={'record':self.bus.name,'name':key,'kind':'json'},timeout=self.budget().left(10))['value']
        except Refusal as error:
            if error.status==404:return None
            raise
    def set(self,key,value):
        self.bus._request('POST','/kv/set',{'record':self.bus.name,'name':key,'kind':'json','how':'set','value':value},timeout=self.budget().left(10))
    def delete(self,key):
        self.bus._request('POST','/kv/delete',{'record':self.bus.name,'name':key,'kind':'json'},timeout=self.budget().left(10))
