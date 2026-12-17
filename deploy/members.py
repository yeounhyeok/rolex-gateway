"""Pin the current administrators of the six-member research group once.

Run only to enroll a verified roster. No usernames, future members, invitations
or Telegram role changes can add an account to this snapshot.
"""
from pathlib import Path
import json
import os
import sys
from check import api

def snapshot(config,mode):
    token, group = config['Token'], config['Research']
    admins = api(token, 'getChatAdministrators', chat_id=group, return_bots=True)
    users = {a['user']['id']: a['user']['is_bot'] for a in admins
             if a['status'] in ('creator','administrator') and not a.get('is_anonymous',False)}
    if len(users)!=6 or len(users)!=api(token,'getChatMemberCount',chat_id=group):
        raise SystemExit('unexpected or incomplete research roster')
    if users.pop(config['Owner'],None) is not False or users.pop(config['BotID'],None) is not True:
        raise SystemExit('owner or bot identity mismatch')
    if sum(users.values())!=2:
        raise SystemExit('unexpected research membership')
    return dict(Mode=mode,Research=group,Owner=config['Owner'],BotID=config['BotID'],Members=users)

if __name__=='__main__':
    os.umask(0o077)
    root=Path.home()/'.rolex'
    current=json.loads((root/'telegram.json').read_text())
    if sys.argv[1:] not in ([],['--enroll-current']):
        raise SystemExit('unexpected enrollment mode')
    mode='owner-tools'
    data=snapshot(current,mode)
    path=root/'research-team.json'
    if sys.argv[1:]:
        with path.open('x') as f:
            json.dump(data,f)
            f.flush()
            os.fsync(f.fileno())
    if not path.exists():
        raise SystemExit('research roster not enrolled')
    if json.loads(path.read_text())!=json.loads(json.dumps(data)):
        raise SystemExit('current and enrolled rosters differ')
    for uid,is_bot in data['Members'].items():
        member=api(current['Token'],'getChatMember',chat_id=current['Research'],user_id=uid)
        if (member['user']['id']!=uid or member['user']['is_bot']!=is_bot
                or member['status'] not in ('member','administrator','creator')):
            raise SystemExit('per-member eligibility mismatch')
    print('verified owner plus 2 people and 2 bots, excluding ROLEX. mode',mode,'pinned',path.exists())
