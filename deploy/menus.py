"""Manage the ROLEX chat menus and preserve the previous commands for each scope."""
import json
import os
import sys
from pathlib import Path
from check import api

common=[
    ("default","내 기본 모델 저장"),("reasoning","추론 강도 선택"),("history","이 대화에서 과거 기록 검색"),("memory","기억과 학습한 절차 관리"),
    ("help","ROLEX 명령어 안내"),("skill","설치된 스킬 사용"),("model","모델 선택 버튼 열기"),("backend","Claude · Codex · Anthropic API 선택"),("new","새 대화 시작"),("restart","작업을 마친 뒤 ROLEX 재시작 · 대화 유지"),
    ("stop","대화 중단 또는 작업 번호로 중단"),("job","별도 작업 시작"),("jobs","작업 목록"),
    ("status","남은 한도 · 5시간과 주간"),("usage","토큰 사용량 · 24시간과 7일"),("continue","작업 이어서 진행 · #번호 요청"),("receipt","작업 결과 요약 · 번호"),
    ("now","현재 답변을 끊고 바로 질문"),("queue","질문을 대기열에 추가")]
private=[("tool","전용 공간 작업 제안"),("approve","제안에 답장하여 승인"),("deny","제안에 답장하여 거절")]
root=Path.home()/'.rolex'
cfg=json.loads((root/'telegram.json').read_text())
token=cfg['Token']
os.umask(0o077)
names=['Owner','Group','Research']
# A previous per-owner menu has higher priority than the research group's chat menu.
if (root/'research-team.json').exists() and (root/'commands-before-Research.json').exists():
    names.append('ResearchOwner')
for name in names:
    target={'type':'chat','chat_id':cfg['Research' if name=='ResearchOwner' else name]}
    if name=='ResearchOwner' or name=='Research' and not (root/'research-team.json').exists():
        target.update(type='chat_member',user_id=cfg['Owner'])
    scope=json.dumps(target)
    before=api(token,'getMyCommands',scope=scope)
    backup=root/('commands-before-'+name+'-'+target['type']+'.json')
    if '--install' in sys.argv and not backup.exists():
        with backup.open('x') as f:json.dump(before,f)
    desired=[dict(command=k,description=v) for k,v in common+(private if name=='Owner' else [])]
    if '--restore' in sys.argv:
        desired=json.loads(backup.read_text())
    if before!=desired and set(sys.argv[1:]) & {'--install','--restore'}:
        if desired:
            assert api(token,'setMyCommands',scope=scope,commands=json.dumps(desired))
        else:
            assert api(token,'deleteMyCommands',scope=scope)
    after=api(token,'getMyCommands',scope=scope)
    print(name,len(before),'->',len(after),'verified',after==desired)
    if after!=desired and len(sys.argv)>1:raise SystemExit('command menu mismatch')
