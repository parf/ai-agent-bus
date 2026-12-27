#!/usr/bin/env python3
"""One kept, sandboxed app identity; one worker for record and cache changes, and bulk jobs polled between messages."""
from datetime import datetime,timezone
import json
import os
from pathlib import Path
import signal
import sys
import threading
import time

HERE=Path(__file__).resolve().parent
SUPPORT=HERE/'support' if (HERE/'support').is_dir() else HERE.parents[1]
sys.path.insert(0,str(SUPPORT/'clients/python'))
sys.path.insert(0,str(SUPPORT/'agents/shared'))
sys.path.insert(0,str(HERE))
from agent_bus import Bus
from agent_bus.errors import BusError
from metadata import dispatch
from blocks import Blocks,OwnKV,Budget
from core import Core
from rules import LARGE_DEADLINE,RagError,Unknown,Incomplete,config,dumps,loads,parse,BODY_MAX,RECORD_MAX,DATA_MAX,CHUNK_MAX,SCALARS_MAX,QUERY_MAX,SEARCH_MODES,METHODS,CATALOGUE_MAX,NAMESPACE_MAX,TABLES_MAX

VERSION=json.loads((HERE/'agent.json').read_text())['version']
POLL=60   # seconds between polls of unfinished bulk jobs


class Agent:
    def __init__(self,bus,cfg):
        self.cfg=None;self.core=None;self.problem='configure RAG block names and collection'
        try:
            cfg=config(cfg);self.cfg=cfg
            backend=Blocks(bus,cfg)
            kv=OwnKV(bus,lambda:self.core.budget)
            self.core=Core(cfg,backend,kv)
        except RagError as error:
            if cfg:self.problem=f'invalid RAG Configuration: {error}'   # say which field, not only that one is wrong
    def capabilities(self):
        # Static discovery is deliberately independent of provider and storage readiness.
        return {'version':VERSION,'methods':list(METHODS),'modes':list(SEARCH_MODES),
                'limits':{'body_bytes':BODY_MAX,'record_bytes':RECORD_MAX,'data_bytes':DATA_MAX,
                          'chunks':CHUNK_MAX,'embedding_scalars':SCALARS_MAX,'query_bytes':QUERY_MAX,
                          'page_records':16,'catalogue_bytes':CATALOGUE_MAX,'namespaces':NAMESPACE_MAX,'tables_per_namespace':TABLES_MAX},
                'embedding_model':None if self.cfg is None else self.cfg['embedding_model'],
                'dimensions':None if self.cfg is None else self.cfg['dimensions']}
    def status(self,envelope=None):
        if self.core is not None:
            try:
                self.core.budget=Budget(envelope);self.core.backend.begin(self.core.budget);self.core.verify()
            except (RagError,BusError):self.core.health='failed: collection verification failed'
        return ('failed: '+self.problem if self.core is None else self.core.health)+' (RAG '+VERSION+')'
    def tick(self):
        """Store the bulk jobs whose #voyage batch ended; between messages only, so the single worker stays single.
        True while a job is unfinished, or may be."""
        if self.core is None:return False
        try:
            self.core.budget=Budget(None,LARGE_DEADLINE);self.core.backend.begin(self.core.budget)
            self.core.bulk.tick()
            return bool(self.core.bulk.pending())
        except Exception:
            # The job stays in the index and the next poll tries again; never log the exception, it may hold text.
            print(json.dumps({'method':'bulk_poll','status':'error'}),file=sys.stderr)
            return True
    def handle(self,message):
        if update(message.body):return None   # a #voyage batch update for a bulk job: the poll reads the state itself
        result=dispatch(HERE,message.ask,handlers={'status':lambda:self.status(message.envelope)},roles=message.roles)
        if result is not None:return result
        method='invalid';status='error'
        try:
            request=parse(message.body);method=request['method']
            if method=='capabilities':
                status='ok';return dumps(self.capabilities())
            if self.core is None:raise RagError(self.problem)
            result=dumps(self.core.run(request,message.envelope))
            status='ok';return result
        except Incomplete as error:
            status='incomplete';return 'incomplete: '+str(error)
        except Unknown as error:
            status='unknown';return 'unknown: '+str(error)
        except RagError as error:return 'error: '+str(error)
        except BusError:
            if method=='prompts' and request.get('action') in ('set','delete'):
                status='unknown';return 'unknown: prompt write outcome unknown; read it before repeating'
            return 'error: bus request failed'
        except (KeyError,TypeError,ValueError,OverflowError,AttributeError):
            return 'error: invalid request, configuration or block response'
        finally:
            print(json.dumps({'method':method,'status':status}),file=sys.stderr)


def update(body):
    """A batch job's state update, as #voyage sends to the route that started it."""
    if not isinstance(body,str) or not body.startswith('{"job":'):return False
    try:value=json.loads(body)
    except ValueError:return False
    return isinstance(value,dict) and 'method' not in value and {'job','seq','state'}<=set(value)


def expired(message):
    end=message.deadline
    return bool(end) and not end.startswith('0001-') and datetime.fromisoformat(end.replace('Z','+00:00'))<=datetime.now(timezone.utc)


def answer(agent,message):
    if expired(message):return   # nobody waits for the answer any more
    try:message.ack()
    except BusError:pass   # the message is taken already: its work must not wait for a receipt
    try:
        result=agent.handle(message)
        if result is None:message.done()
        else:message.reply(result)
    except Exception as error:
        # The type only: a message may carry the request or a private value.
        print(json.dumps({'method':'answer','status':'error','error':type(error).__name__}),file=sys.stderr)


def main():
    # Direct package help must work without an identity, key, or Configuration.
    result=dispatch(HERE,os.environ.get('AGENT_BUS_ASK'),handlers={'status':lambda:'unknown: RAG '+VERSION+' has not verified its collection'})
    if result is not None:print(result);return 0
    stop=threading.Event()
    signal.signal(signal.SIGTERM,lambda *_:stop.set())
    signal.signal(signal.SIGINT,lambda *_:stop.set())
    try:
        with Bus(timeout=10) as bus:
            try:cfg=bus.config
            except BusError:cfg=None
            agent=Agent(bus,cfg)
            # On demand: end after this long without work; the runner starts the agent when a message waits.
            idle,used=float(os.environ.get('AGENT_BUS_IDLE') or 'inf'),time.monotonic()
            polled,unfinished=used,False
            while not stop.is_set():
                # Never cut this read: a message already on its way would be lost.
                message=bus.consume(wait=5)
                if message is not None and not message.receipt and not message.re:
                    answer(agent,message);used=time.monotonic()
                # Bulk jobs are polled with no message in hand, and once more before the end.
                ending=message is None and time.monotonic()-used>=idle
                if time.monotonic()-polled>=POLL or ending and not unfinished:
                    unfinished=agent.tick();polled=time.monotonic()
                    if ending and not unfinished:break
        return 0
    except BusError:
        print('rag: bus unavailable',file=sys.stderr);return 1


if __name__=='__main__':sys.exit(main())
