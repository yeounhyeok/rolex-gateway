# ROLEX 운영 가이드

2026년 12월 17일에 기존 봇의 Telegram 수신을 Go 프로세스 한 개로 옮겼습니다. 이전 날짜의 전환 기록과 실험용 실행 경로는 현재 운영 설정과 다릅니다.

## 메시지를 처리하는 곳

- `rolex.service`가 `~/.rolex/direct direct`를 실행합니다. 이 프로세스만 Telegram에서 업데이트를 가져옵니다. 웹훅이 있거나 봇 ID가 다르면 시작하지 않습니다.
- 개인 DM과 등록된 개인 포럼에서는 소유자가 보낸 메시지만 처리합니다. 같은 포럼에서 새로 만든 토픽도 토픽별 대화를 갖습니다. 토픽 199의 기존 예약 알림은 유지됩니다. 헤르메스 접두어나 접속 장애로 처리 주체가 바뀌지 않습니다.
- 공동연구 포럼은 별도 프로필입니다. ROLEX가 해당 그룹의 업데이트를 SQLite의 research_queue에 기록합니다. 기존 프로필이 로컬에서 받아 처리하며 다음 offset으로 확인하면 페이로드를 비웁니다. 큐 확인은 모델 응답이나 답장 완료를 보장하지 않습니다.
- 공동연구 프로필과 예약 작업, Discord, API, 웹훅은 기존 Hermes 서비스에서 실행합니다. 예약 실행기는 한 개입니다. `50-rolex.conf`는 서비스 시작 시 `research.py`를 실행합니다. 이 래퍼가 python-telegram-bot의 HTTPXRequest에서 수신과 웹훅 삭제, 메뉴 변경을 가로챕니다. Hermes 로그의 polling 표시는 이 로컬 큐에도 나타납니다. Hermes나 python-telegram-bot을 갱신할 때는 래퍼 테스트와 실제 두 서비스의 상태를 확인합니다. 별도 Hermes 수신기를 시작하지 않습니다.
- 일반 대화 워커 2개와 작업 워커 1개가 Claude 로그인 2개를 공유합니다. 같은 로그인에서는 한 번에 한 세션만 실행합니다. 다른 대화가 같은 로그인을 쓰면 먼저 열린 유휴 세션을 종료하고 필요할 때 해당 세션 ID로 재개합니다.
- 모델 설정은 전체 대화에 공통입니다. 기본 모델 별칭은 sonnet입니다. 실행 중 모델을 바꾸면 현재 답변까지 기존 모델로 완료합니다. 계정 확인과 인증 유지 호출이 실행 중 세션과 겹치지 않도록 계정별 worker.lease를 사용합니다.
- 도구 실행 전 확인된 인증·한도 거절은 이전에 확인된 연결을 유지합니다. 작업 실행 여부가 불명확하거나 권한이 철회된 경우 자동 재실행하지 않습니다. 전환 이전에 삭제된 연결은 임의로 다른 세션에 붙이지 않았습니다.
- 포럼은 웹 도구와 첨부 분석을 지원합니다. DM은 계정별 work 폴더의 파일 도구도 지원합니다. 범용 셸과 무조건 승인 모드는 꺼져 있습니다. CLI의 제한 모드는 OS 격리를 대신하지 않습니다. DM의 과거 대화 검색, 기억과 스킬은 기존 Hermes 자료를 읽습니다.
- 사진과 PDF는 5MiB, UTF-8 텍스트는 128KiB까지 처리합니다. 음성 전사와 영상 해석은 지원하지 않습니다. 첨부는 실행할 때 Telegram에서 가져와 모델에 전달합니다. CLI의 네이티브 기록에는 입력이 남을 수 있습니다.

## 운영 점검

```bash
cd ~/work/rolex-gateway
python3 -B deploy/health.py
systemctl --user status rolex.service rolex-keepalive.timer --no-pager
journalctl --user -u rolex.service -n 40 --no-pager
./bin/direct schedule-audit ~/.hermes
python3 -B deploy/research.py test
python3 -B deploy/menus.py
```

`poll.ok`와 `shared.ok`는 각각 현재 서비스의 PID와 최근 정상 처리 시각을 확인하는 파일입니다. `accepted`는 접수, `confirmed=true`는 모델 처리 확인, `telegram delivery confirmed`는 Telegram 응답 확인입니다. 인증 거절과 중복 여부를 별도로 기록합니다. 채팅에서 `/status`로 현재 수신기와 설정 모델, 대기 건수를 확인합니다. 이 명령은 모델을 호출하지 않습니다.

운영 설정은 권한 0600인 `~/.rolex/telegram.json`과 `account-identities`에 있습니다. 전환 시점에 봇과 사용자 및 포럼을 검증해 등록했습니다. 기존 Hermes 환경 파일의 변경이 이 설정에 자동으로 반영되지 않습니다. 봇 토큰이나 허용 범위를 바꿀 때는 두 서비스의 설정을 함께 갱신합니다. 비밀 파일을 저장소에 추가하지 않습니다.

## 테스트와 빌드

```bash
export PATH="$HOME/.local/share/rolex/go1275/go/bin:$PATH"
go vet ./...
go test -race -count=1 ./...
go build -trimpath -buildvcs=false -o bin/direct ./cmd/rolex
sha256sum bin/direct
```

실제 계정 호출이 필요한 검증은 선택 사항이며 사용량이 발생합니다. 아래 테스트는 텔레그램 메시지를 전송하지 않습니다.

```bash
ROLEX_NATIVE_CHECK=yes go test -count=1 -run TestExplicitNativeCheck -v ./internal/backend/claude
ROLEX_E2E=yes go test -count=1 -run TestOptInDirectNative -v ./cmd/rolex
```

운영 빌드의 SHA-256은 `deploy/install.yml`에 고정합니다. 동일 내용을 로컬 IaC 작업 트리 `~/.hermes/cache/scratch/rolex-prod-iac/playbooks/rolex.yml`에 반영합니다. 기존 설치가 있는 arm2에서 `ansible-playbook -i localhost, deploy/install.yml`로 적용합니다. 스크립트만 바뀌면 `-e force_deploy=true`가 필요합니다. 기존 서비스와 계정이 없는 새 호스트용 설치 프로그램은 포함하지 않습니다.

## 전환 복구

백업은 `~/.local/share/rolex-backups/direct-20261217`에 있습니다. 기존 시스템으로 돌아가야 할 때는 진행 중인 요청과 공동연구 큐를 먼저 확인합니다. 아래 명령은 수신기를 바꾸므로 운영 전환 시에만 실행합니다.

```bash
cd ~/work/rolex-gateway
python3 -B deploy/activate.py --rollback
python3 -B deploy/menus.py --restore
```

기존 Hermes 단독 수신과 이전 Rolex 중계를 복구합니다. 최신 DB를 백업으로 덮어쓰지 않습니다. 복구 뒤 다시 직접 수신으로 전환할 때는 `-e force_deploy=true`와 `python3 -B deploy/menus.py --install`을 사용합니다.
