"""Fixed network worker; requests arrive only on its private stdin pipe."""
import json
import base64
from datetime import datetime,timezone
import sys
from policy import Refused,Policy,curl_fields,get_fields,GET_VALIDATORS
from transport import get,get_meta,curl,ContentError,Uncertain
from extract import extract,extract_main,WARNING_TEXT,OUTPUT_MAX


def json_answer(fields):
    return json.dumps({'warning':WARNING_TEXT,**fields},ensure_ascii=False,separators=(',',':'),allow_nan=False)


def raw_answer(reply):
    try:text=reply.data.decode('utf-8');encoding='utf-8'
    except UnicodeError:text=base64.b64encode(reply.data).decode();encoding='base64'
    def output():return json_answer({'status':reply.status,'headers':reply.headers,'body':text,'body_encoding':encoding})
    result=output()
    if len(result.encode())>OUTPUT_MAX and encoding=='utf-8':
        text=base64.b64encode(reply.data).decode();encoding='base64';result=output()
    if len(result.encode())>OUTPUT_MAX:raise Uncertain('request was sent; answer exceeds limits; do not retry automatically')
    return result


def meta_answer(reply,format,main=False):
    headers={}
    for name,value in reply.headers:headers.setdefault(name.lower(),value)
    text=None;found=False
    if 200<=reply.status<300 and reply.data:
        text,found=extract_main(reply.data,reply.content_type,format,reply.final,warn=False,main=main)
    elif 200<=reply.status<300:text=''
    picked={'main':found} if main else {}
    result=json_answer({**picked,
        'status':reply.status,'url':reply.final,
        'fetched_at':datetime.now(timezone.utc).isoformat(timespec='seconds').replace('+00:00','Z'),
        'content_type':headers.get('content-type'),'etag':headers.get('etag'),
        'last_modified':headers.get('last-modified'),'text':text,
    })
    if len(result.encode())>OUTPUT_MAX:raise ContentError('output too large')
    return result


def perform(request):
    try:
        options={'policy':Policy({'allow':request['allow']})} if 'allow' in request else {}
        if request.get('method')=='curl':
            reply=curl(request['url'],verb=request['verb'],headers=request['headers'],body=base64.b64decode(request['body_base64'],validate=True),budget=request['timeout'],**options)
            return {'ok':True,'body':raw_answer(reply),'class':'ok','bytes':len(reply.data)}
        if request.get('meta'):
            validators={header:request[key] for key,header in GET_VALIDATORS.items() if key in request}
            reply=get_meta(request['url'],headers=validators,budget=request['timeout'],**options)
            return {'ok':True,'body':meta_answer(reply,request['format'],request.get('main',False)),'class':'ok','bytes':len(reply.data)}
        data,mime,final=get(request['url'],budget=request['timeout'],**options)
        body=extract(data,mime,request['format'],final,main=request.get('main',False))
        return {'ok':True,'body':body,'class':'ok','bytes':len(data)}
    except Uncertain as error:
        return {'ok':False,'body':'unknown: '+str(error),'class':'unknown','bytes':0}
    except Refused as error:
        reason=str(error)
        return {'ok':False,'body':'error: could not fetch that URL','class':reason if reason in ('url','port','address','dns','connection','protocol','downgrade','timeout','allowlist') else 'network','bytes':0}
    except ContentError as error:
        return {'ok':False,'body':'error: '+str(error),'class':'content','bytes':0}
    except Exception:
        if request.get('method')=='curl':return {'ok':False,'body':'unknown: request may have been sent; response unavailable; do not retry automatically','class':'unknown','bytes':0}
        return {'ok':False,'body':'error: could not fetch that URL','class':'network','bytes':0}


def main():
    try:
        raw=sys.stdin.buffer.read(2*1024*1024+1)
        if len(raw)>2*1024*1024:raise ValueError()
        request=json.loads(raw)
        if not isinstance(request,dict) or type(request.get('timeout')) not in (int,float) or not 0<request['timeout']<=60:raise ValueError()
        if 'allow' in request:Policy({'allow':request['allow']})
        fields={k:v for k,v in request.items() if k not in ('timeout','allow')}
        if request.get('method')=='curl':
            normalized=curl_fields(fields)
        else:
            normalized=get_fields(fields)
        if fields.keys()!=normalized.keys():raise ValueError()
        request.update(normalized)
        result=perform(request)
    except Exception:
        result={'ok':False,'body':'error: could not fetch that URL','class':'worker','bytes':0}
    print(json.dumps(result,ensure_ascii=False,allow_nan=False))


if __name__=='__main__':main()
