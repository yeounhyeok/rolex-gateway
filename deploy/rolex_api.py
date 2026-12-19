"""Private Open WebUI text chat endpoint. No Telegram identity, local tools or inbound hooks."""
import contextlib
import hmac
import json
import os
import re
import shlex
import signal
import subprocess
import threading
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import urlsplit
from pathlib import Path

import requests
import rolex_cron as rc
import rolex_env as env

ROOT = rc.ROOT
LIMIT = threading.BoundedSemaphore(7)
UPSTREAM = {'ollama-cloud': ('https://ollama.com/v1/chat/completions', 'OLLAMA_API_KEY'),
            'deepseek': ('https://api.deepseek.com/v1/chat/completions', 'DEEPSEEK_API_KEY')}


def codex_limits(model):
    raw, usable = rc.CONTEXT_CAP, rc.CONTEXT_CAP
    try:
        catalog = json.loads((rc.HOME/'.codex/models_cache.json').read_text())
        row = next(item for item in catalog['models'] if item['slug'] == model)
        pct = int(row['effective_context_window_percent'])
        declared = int(row['context_window'])
        if 0 < pct <= 100 and declared > 0:
            raw = min(declared, (rc.CONTEXT_CAP * 100 + pct - 1) // pct)
            usable = raw * pct // 100
    except (OSError, ValueError, KeyError, TypeError, StopIteration):
        pass
    return ['-c', f'model_context_window={raw}', '-c', f'model_auto_compact_token_limit={usable * rc.COMPACT_PERCENT // 100}',
            '-c', f'model_post_turn_compact_threshold_percent={rc.COMPACT_PERCENT}']


def account_routes(routes,cache):
    # Never silently substitute a different model for a retired alias.
    try:
        models=json.loads(cache.read_text())['models']
        visible={row['slug'] for row in models if row.get('visibility')=='list'
                 and row.get('supported_in_api') and re.fullmatch(r'gpt-[a-zA-Z0-9.-]+',row['slug'])}
    except (OSError,ValueError,KeyError,TypeError,AttributeError):
        return routes
    if not visible:
        return routes
    result={k:v for k,v in routes.items() if v['provider']!='openai-codex' or v['model'] in visible}
    for model in sorted(visible):
        result.setdefault('rolex-'+model,dict(provider='openai-codex',model=model))
    return result


def config():
    host = subprocess.check_output(['tailscale','ip','-4'], text=True, timeout=10).strip()
    raw = env.private(env.LIVE)
    if env.ENV.readlink()!=env.LIVE or env.render(raw,host)!=raw:
        raise ValueError('invalid runtime configuration')
    keys = {'API_SERVER_KEY', 'OLLAMA_API_KEY', 'DEEPSEEK_API_KEY'}
    values = {}
    for line in raw.decode().splitlines():
        name, _, value = line.partition('=')
        if name in keys:
            values[name] = shlex.split(value)[0]
    if not values.get('API_SERVER_KEY') or values['API_SERVER_KEY']=='no-key-required':
        raise ValueError('authentication required')
    routes=json.loads(env.private(ROOT/'api-routes.json'))
    if not routes or not all(row.get('provider') in (*UPSTREAM,'anthropic','custom:anthropic-api','openai-codex')
                             and row.get('model') for row in routes.values()):
        raise ValueError('invalid routes')
    return host,values,account_routes(routes,Path.home()/'.codex/models_cache.json')


def messages(body):
    if not isinstance(body,dict) or not isinstance(body.get('messages'),list) or not body['messages']:
        raise ValueError
    out=[]
    for item in body['messages']:
        if not isinstance(item,dict) or item.get('role') not in ('system','developer','user','assistant'):
            raise ValueError
        text=item.get('content')
        if isinstance(text,list):
            if not all(isinstance(x,dict) and x.get('type')=='text' and isinstance(x.get('text'),str) for x in text):
                raise ValueError
            text='\n'.join(x['text'] for x in text)
        if not isinstance(text,str):
            raise ValueError
        out.append({'role':item['role'],'content':text})
    if not any(m['role']=='user' for m in out):
        raise ValueError
    return out


def run_cli(args, prompt, environ, codex):
    import tempfile
    with tempfile.TemporaryDirectory(dir=env.LIVE.parent) as work, tempfile.TemporaryFile(dir=work) as data:
        data.write(prompt.encode())
        data.seek(0)
        child=subprocess.Popen(args,stdin=data,stdout=subprocess.PIPE,stderr=subprocess.DEVNULL,
                               cwd=work,env=environ,start_new_session=True)
        def stop():
            if child.poll() is None:
                with contextlib.suppress(ProcessLookupError):
                    os.killpg(child.pid,signal.SIGKILL)
        timer=threading.Timer(900,stop)
        timer.start()
        finished=False
        text=False
        try:
            for line in child.stdout:
                entry=json.loads(line)
                kind=entry.get('type')
                if codex:
                    item=entry.get('item') or {}
                    if kind=='item.completed' and item.get('type')=='agent_message' and item.get('text'):
                        text=True
                        yield item['text']
                    if kind=='turn.completed':
                        finished=True
                elif kind=='stream_event':
                    delta=entry.get('event',{}).get('delta',{})
                    if delta.get('type')=='text_delta' and delta.get('text'):
                        text=True
                        yield delta['text']
                elif kind=='result':
                    finished=not entry.get('is_error') and entry.get('subtype')=='success'
                    if finished and not text and entry.get('result'):
                        text=True
                        yield entry['result']
            if child.wait() or not finished or not text:
                raise RuntimeError('chat failed')
        finally:
            timer.cancel()
            stop()
            child.stdout.close()
            child.wait()


def generate(route, history, values):
    provider, model=route['provider'],route['model']
    if provider in UPSTREAM:
        url,key=UPSTREAM[provider]
        body={'model':model,'messages':history,'stream':True}
        if route.get('reasoning_effort'):
            body['reasoning_effort']=route['reasoning_effort']
        with requests.post(url,json=body,headers={'Authorization':'Bearer '+values[key]},
                           timeout=(10,300),allow_redirects=False,stream=True) as resp:
            if resp.status_code!=200:
                raise RuntimeError('upstream failed')
            for line in resp.iter_lines(chunk_size=1):
                if not line.startswith(b'data:'):
                    continue
                data=line[5:].strip()
                if data==b'[DONE]':
                    return
                for choice in json.loads(data).get('choices',[]):
                    value=choice.get('delta',{}).get('content')
                    if value:
                        yield value
            raise RuntimeError('incomplete stream')
    prompt=('Answer the final user message in this JSON conversation. Use only the supplied conversation. '
            'This is a private text chat with no tools. Respond directly in the user’s language.\n'
            +json.dumps(history,ensure_ascii=False))
    environ=rc.environment()
    if provider=='openai-codex':
        args=['codex','exec','--json','--ephemeral','--ignore-user-config','--ignore-rules',
              '--sandbox','read-only','--skip-git-repo-check','--model',model,'-c','web_search="disabled"',
              '-c','model_reasoning_effort="high"']
        args.extend(codex_limits(model))
        for feature in ('apps','shell_tool','unified_exec','multi_agent_v2'):
            args.extend(['-c','features.'+feature+'=false'])
        yield from run_cli(args+['-'],prompt,environ,True)
        return
    direct=provider=='custom:anthropic-api'
    with (contextlib.nullcontext(ROOT/'accounts/anthropic-api') if direct else rc.account()) as base:
        environ.update(CLAUDE_CONFIG_DIR=str(base/'.claude'), DISABLE_AUTOUPDATER='1',
                       CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC='1', CLAUDE_CODE_DISABLE_AUTO_MEMORY='1', **rc.CLAUDE_COMPACT)
        if direct:
            environ['ANTHROPIC_API_KEY']=env.private(ROOT/'anthropic.key').decode().strip()
        args=[str(rc.HOME/'.local/bin/claude'),'-p','--model',model,'--no-session-persistence',
              '--strict-mcp-config','--disable-slash-commands','--setting-sources','','--tools','',
              '--output-format','stream-json','--verbose','--include-partial-messages']
        if 'haiku' not in model:
            args.extend(['--effort','high'])
        yield from run_cli(args,prompt,environ,False)


class Chat(BaseHTTPRequestHandler):
    def log_message(self,*args):
        pass

    def reply(self,code,data):
        raw=json.dumps(data,ensure_ascii=False).encode()
        self.send_response(code)
        self.send_header('Content-Type','application/json')
        self.send_header('Content-Length',str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def auth(self):
        auth=self.headers.get('Authorization','')
        if hmac.compare_digest(auth.encode(),('Bearer '+self.server.values['API_SERVER_KEY']).encode()):
            return True
        self.reply(401,{'error':{'message':'unauthorized'}})
        return False

    def do_GET(self):
        path=urlsplit(self.path).path.rstrip('/')
        if path=='/health':
            return self.reply(200,{'status':'ok'})
        if not self.auth():
            return
        if path!='/v1/models':
            return self.reply(404,{'error':{'message':'not found'}})
        return self.reply(200,{'object':'list','data':[dict(id=k,object='model',owned_by='rolex',created=0)
                                                     for k in self.server.routes]})

    def do_POST(self):
        self.connection.settimeout(45)
        if not self.auth():
            return
        if urlsplit(self.path).path.rstrip('/')!='/v1/chat/completions':
            return self.reply(404,{'error':{'message':'not found'}})
        try:
            size=int(self.headers.get('Content-Length','0'))
            if not 0<size<=8*1024*1024 or self.headers.get('Transfer-Encoding'):
                raise ValueError
            body=json.loads(self.rfile.read(size))
            history=messages(body)
            model=body.get('model','rolex')
            if not isinstance(model,str) or model not in self.server.routes:
                raise ValueError
        except (ValueError,RecursionError):
            return self.reply(400,{'error':{'message':'expected a listed model and text messages'}})
        if not LIMIT.acquire(blocking=False):
            return self.reply(429,{'error':{'message':'busy'}})
        started=False
        meta=dict(id='chatcmpl-'+uuid.uuid4().hex,model=model,created=int(time.time()))
        def chunk(delta,end=None):
            obj=dict(meta,object='chat.completion.chunk',choices=[dict(index=0,delta=delta,finish_reason=end)])
            self.wfile.write(b'data: '+json.dumps(obj,ensure_ascii=False).encode()+b'\n\n')
        try:
            with contextlib.closing(generate(self.server.routes[model],history,self.server.values)) as events:
                if body.get('stream') is not True:
                    text=''.join(events)
                    if not text:
                        raise RuntimeError
                    return self.reply(200,dict(meta,object='chat.completion',choices=[
                        dict(index=0,message=dict(role='assistant',content=text),finish_reason='stop')]))
                for value in events:
                    if not started:
                        self.send_response(200)
                        self.send_header('Content-Type','text/event-stream')
                        self.send_header('Cache-Control','no-cache')
                        self.end_headers()
                        started=True
                        chunk({'role':'assistant'})
                    chunk({'content':value})
                if not started:
                    raise RuntimeError
                chunk({},'stop')
                self.wfile.write(b'data: [DONE]\n\n')
        except (BrokenPipeError,ConnectionResetError):
            pass
        except Exception as exc:
            print('chat failed',type(exc).__name__,flush=True)
            if not started:
                return self.reply(502,{'error':{'message':'model request failed'}})
            self.wfile.write(b'data: {"error":{"message":"incomplete model response"}}\n\n')
        finally:
            LIMIT.release()


class Server(ThreadingHTTPServer):
    def get_request(self):
        client,addr=super().get_request()
        client.settimeout(45)
        return client,addr


if __name__=='__main__':
    import sys
    os.umask(0o077)
    host,values,routes=config()
    port=8642
    if sys.argv[1:]==['--stage']:
        host,port='127.0.0.1',18642
    with Server((host,port),Chat) as server:
        server.values,server.routes=values,routes
        server.serve_forever()
