from contextlib import contextmanager
import json
from pathlib import Path
import sys
import unittest
from unittest.mock import patch

import rolex_api as api


class ChatTests(unittest.TestCase):
    def test_codex_selection(self):
        from tempfile import TemporaryDirectory
        with TemporaryDirectory() as temp:
            cache=Path(temp)/'models.json'
            cache.write_text(json.dumps(dict(models=[
                dict(slug='gpt-new',visibility='list',supported_in_api=True),
                dict(slug='gpt-retired',visibility='hide',supported_in_api=True)])))
            routes={'rolex':dict(provider='anthropic',model='sample'),
                    'old':dict(provider='openai-codex',model='gpt-retired')}
            visible=api.account_routes(routes,cache)
            self.assertEqual(set(visible),{'rolex','rolex-gpt-new'})
            self.assertEqual(visible['rolex-gpt-new']['model'],'gpt-new')
            self.assertIn('old',routes)

    def test_text_messages(self):
        text=[dict(role='user', content=[dict(type='text',text='hello')])]
        self.assertEqual(api.messages({'messages':text}),[dict(role='user',content='hello')])
        for bad in ([],[{'role':'user','content':[{'type':'image_url'}]}],
                    [{'role':'tool','content':'output'}],[{'role':'user','content':None}]):
            with self.assertRaises(ValueError):
                api.messages({'messages':bad})

    def test_event_streams(self):
        claude=[dict(type='stream_event',event=dict(delta=dict(type='text_delta',text='ok'))),
                dict(type='result',subtype='success',result='ok')]
        codex=[dict(type='item.completed',item=dict(type='agent_message',text='done')),dict(type='turn.completed')]
        with patch.object(api.env,'LIVE',Path('/tmp/fixture')):
            for events,mode,expected in ((claude,False,['ok']),(codex,True,['done'])):
                def cmd(data):
                    return [sys.executable,'-c','print('+repr('\n'.join(json.dumps(e) for e in data))+')']
                self.assertEqual(list(api.run_cli(cmd(events),'test',{},mode)),expected)
                with self.assertRaises(RuntimeError):
                    list(api.run_cli(cmd(events[:-1]),'test',{},mode))

    def test_local_providers_are_isolated(self):
        @contextmanager
        def account():
            yield Path('/test')
        with patch.object(api.rc,'account',account),patch.object(api,'run_cli',return_value=iter(['ok'])) as f:
            list(api.generate(dict(provider='anthropic',model='allowed'),[],{}))
            args,_,env,_=f.call_args.args
            self.assertIn('--strict-mcp-config',args)
            self.assertEqual(args[args.index('--tools')+1],'')
            self.assertNotIn('API_SERVER_KEY',env)
            self.assertEqual(env['CLAUDE_CODE_AUTO_COMPACT_WINDOW'],'278048')
            self.assertEqual(env['CLAUDE_AUTOCOMPACT_PCT_OVERRIDE'],'80')
            list(api.generate(dict(provider='openai-codex',model='allowed'),[],{}))
            args=f.call_args.args[0]
            self.assertIn('features.shell_tool=false',args)
            self.assertIn('features.apps=false',args)
            self.assertIn('read-only',args)
            self.assertIn('model_auto_compact_token_limit=206438',args)

    def test_codex_windows(self):
        from tempfile import TemporaryDirectory
        with TemporaryDirectory() as temp, patch.object(api.rc,'HOME',Path(temp)):
            path=Path(temp)/'.codex/models_cache.json'
            path.parent.mkdir()
            path.write_text(json.dumps(dict(models=[
                dict(slug='long',effective_context_window_percent=95,context_window=1000000),
                dict(slug='short',effective_context_window_percent=95,context_window=100000)])))
            for key,raw,limit in [('long',271630,206438),('short',100000,76000),('unknown',258048,206438)]:
                options=api.codex_limits(key)
                self.assertIn(f'model_context_window={raw}',options)
                self.assertIn(f'model_auto_compact_token_limit={limit}',options)
                self.assertIn('model_post_turn_compact_threshold_percent=80',options)

    def test_upstream_boundaries(self):
        with patch.object(api.requests,'post') as post:
            resp=post.return_value.__enter__.return_value
            resp.status_code=200
            resp.iter_lines.return_value=[b'data: {"choices":[{"delta":{"content":"ok"}}]}',b'data: [DONE]']
            for name,(url,key) in api.UPSTREAM.items():
                self.assertEqual(list(api.generate(dict(model='test',provider=name),[],{key:'fixture'})),['ok'])
                self.assertEqual(post.call_args.args,(url,))
                self.assertFalse(post.call_args.kwargs['allow_redirects'])
