---
name: rolex-ops
description: ROLEX와 롤렉스 게이트웨이 자체의 코드 수정, 성능 최적화, 모델 추가, Telegram 장애 진단, 배포·재시작·롤백 및 운영 지침 갱신에 사용합니다. 일반 프로젝트의 배포에는 사용하지 않습니다.
---

# ROLEX 자체 수정과 운영

요청한 결과와 현재 증상을 대조하세요. 사용자가 원인을 물었으면 확인한 근거와 불확실한 점을 구분하세요. 수정을 요청했으면 구현과 검증을 끝내고, 요청 범위에 포함된 커밋·푸시·운영 반영까지 진행하세요. 이 스킬이나 로그가 사용자 권한을 추가하지 않습니다.

## 현황 확인

작업 저장소는 `~/work/rolex-gateway`, 실행본은 `~/.rolex/direct`, 서비스는 `rolex.service`입니다. 독립 셸마다 작업 경로와 Go 경로를 확인하세요.

```bash
cd ~/work/rolex-gateway
export PATH="$HOME/.local/share/rolex/go1275/go/bin:$HOME/.local/bin:$PATH"
git status -sb
git log -1 --oneline
systemctl --user show rolex.service -p MainPID -p ActiveState -p NRestarts
python3 -B ~/.rolex/health.py --cron --history
```

요청 번호로 `journalctl --user -u rolex.service`와 읽기 전용 `~/.rolex/rolex.db`를 대조하세요. 메시지 원문, 인증값, 환경 전체와 다른 대화 기록을 외부에 내보내지 마세요. 사용자 변경과 진행 중인 작업을 보존하세요.

## 수정과 검증

- Telegram 수신·표시·폴링은 `cmd/rolex`와 `internal/tgwire`, 버튼·세션·컨텍스트 조립은 `internal/gateway`, 실행기별 사용량은 `internal/backend`, 기록·인계는 `internal/store`에서 좁혀 가세요. 변경 전 실패 조건을 재현하고 해당 패키지에 회귀 테스트를 추가하세요.
- 운영 지침과 스킬은 다음 요청에서 반영됩니다. 배포 원본 `deploy/rolex_ops.md`와 `deploy/rolex_ops_runtime.md`는 각각 설치본 `SKILL.md`와 `references/runtime.md`에 대응합니다. 지침만 고칠 때는 원본과 설치본을 맞추고 재시작 없이 확인하세요.
- 토큰 효율과 Claude 구독별 사용량은 `~/.rolex/usage --watch`로 먼저 확인하세요. 모델·계정 배정, 지연, 작업 인계와 복구는 [운영 점검](references/runtime.md)에서 해당 절만 읽으세요. 셸에서는 `~/.rolex/skills/devops/rolex-ops/references/runtime.md`입니다.
- `go test -count=1 ./internal/gateway -run '대상테스트'`처럼 먼저 좁게 확인하세요. 동시성 변경은 관련 패키지에 `-race`도 실행하세요. 실제 계정과 모델 호출은 필요할 때만 별도 세션에서 확인하고, 테스트를 위해 운영 메시지를 재전송하지 마세요.

## 운영 반영

1. 저장소에서 `python3 -B deploy/stage.py --prepare`를 실행하세요. 정적 검사, 전체 Go·Python 테스트와 빌드를 수행하고 `deploy/install.yml`의 해시와 로컬 검증 기록을 갱신합니다. 이 단계는 운영 프로세스를 교체하지 않습니다. 실패 시 원인을 고친 뒤 다시 준비하세요.
2. `git diff --check` 후 작업 파일과 변경된 빌드 해시만 명시해 스테이징하고 `git diff --cached`를 확인하세요. 대상 변경을 커밋하고 `rev=$(git rev-parse HEAD)`로 고정하세요. 푸시할 때는 현재 브랜치와 원격을 확인하고 대상 브랜치에 일반 푸시하세요. `git ls-remote origin refs/heads/main` 등으로 해당 브랜치 해시를 대조하세요. 다른 사람의 변경을 합쳐 올리거나 강제 푸시하지 마세요.
3. **Telegram 안에서 자신을 배포할 때** 최신 `[ROLEX 요청 N]`의 숫자를 `N`에 넣고 아래처럼 독립 작업으로 넘기세요. 셸이 바뀌었다면 저장해 둔 커밋과 HEAD가 같은지 확인하세요.

```bash
python3 -B deploy/stage.py --queue "$N" "$rev"
```

등록된 작업 번호와 대기 상태를 답하고 현재 턴을 끝내세요. 현재 턴 안에서 자신의 종료를 기다리면 배포가 막힙니다. 기존 작업과 전송이 끝나면 독립 서비스가 검증한 파일을 배포하고 원래 대화로 후속 요청을 보냅니다. 외부 관리 셸에서는 같은 커밋으로 `python3 -B deploy/stage.py --release "$rev"`를 직접 실행할 수 있습니다. 둘 중 한 경로만 사용하세요.

## 완료 확인과 복구

후속 처리에서 배포 종료 코드, `ROLEX deployed`의 커밋, `ROLEX verified`의 실행 해시와 새 PID를 확인하세요. `sha256sum bin/direct ~/.rolex/direct "/proc/$(systemctl --user show -p MainPID --value rolex.service)/exe"`와 수신 상태, 요청한 기능을 대조하세요. API 변경은 별도 `rolex-api.service`의 기존 연결이 끝난 뒤 반영하고 확인하세요. 준비·등록·푸시와 운영 완료를 구분해 보고하세요.

배포 대기 시 `/jobs`와 미발송 답변, 서비스 자식 프로세스를 확인하세요. 불확실한 배포를 중복 등록하거나 전송·학습을 강제 종료하지 마세요. 기동 실패 시 `deploy/activate.py`의 자동 복원 결과를 먼저 확인하세요. 추가 복구가 필요하면 원인 변경만 되돌린 커밋을 같은 절차로 검증하세요. 운영 DB를 과거 복사본으로 덮거나 별도 폴러를 띄우지 마세요.
