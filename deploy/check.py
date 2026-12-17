from pathlib import Path
import json, urllib.request, urllib.parse,sys
def api(token,method,**fields):
    try:
        req=urllib.request.Request('https://api.telegram.org/bot'+token+'/'+method,urllib.parse.urlencode(fields).encode())
        with urllib.request.urlopen(req,timeout=10) as resp:
            obj=json.load(resp)
            assert obj['ok']
            return obj['result']
    except Exception as e:
        raise SystemExit(method+' failed '+type(e).__name__)
def check(c):
    token=c['Token']
    me=api(token,'getMe')
    assert me['id']==c['BotID'] and me['username'].lower()=='hermes_rolex_bot'
    wh=api(token,'getWebhookInfo')
    assert not wh['url']
    print('identity verified, webhook unset, pending',wh['pending_update_count'])
    for k in ['Group','Research']:
        chat=api(token,'getChat',chat_id=c[k])
        assert chat['id']==c[k] and chat['is_forum']
        print(k,'forum verified')
        for field in ['BotID','Owner']:
            member=api(token,'getChatMember',chat_id=c[k],user_id=c[field])
            print(field,member['status'])
            assert member['status'] in ('member','administrator','creator')
if __name__=='__main__':check(json.loads((Path.home()/'.rolex/telegram.json').read_text()))
