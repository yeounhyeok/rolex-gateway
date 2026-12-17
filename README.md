# ROLEX 운영 가이드

2026년 12월 17일에 기존 봇의 Telegram 수신을 Go 프로세스 한 개로 옮겼습니다. 이전 날짜의 전환 기록과 실험용 실행 경로는 현재 운영 설정과 다릅니다.

## 메시지를 처리하는 곳

- `rolex.service`가 `~/.rolex/direct direct`를 실행합니다. 이 프로세스만 Telegram에서 업데이트를 가져옵니다. 웹훅이 있거나 봇 ID가 다르면 시작하지 않습니다.
- 개인 DM과 등록된 개인 포럼에서는 소유자가 보낸 메시지만 처리합니다. 같은 포럼에서 새로 만든 토픽도 토픽별 대화를 갖습니다. 토픽 199의 기존 예약 알림은 유지됩니다. 헤르메스 접두어나 접속 장애로 처리 주체가 바뀌지 않습니다.
- Research Library 617에서는 등록된 소유자가 직접 보낸 봇 멘션, 봇 메시지에 대한 답장, 명령을 ROLEX가 처리합니다. 일반 대화와 다른 봇 대상 명령은 실행하지 않습니다. 다른 멤버와 봇, 콜백 등은 기존 research_queue를 통해 Hermes로 전달합니다. 새 그룹 가입이나 표시 이름으로 권한이 생기지 않습니다.
- 공동연구 포럼의 소유자 요청은 Telegram 관리자 자격을 확인합니다. 토픽별로 별도 세션을 사용하고 일반 대화에서는 같은 메시지에 도구 이름과 작성 중인 문장을 표시한 뒤 최종 답변으로 교체합니다. 연속된 같은 도구는 횟수로 묶습니다. 도구 인수와 실행 로그를 진행 메시지로 전송하지 않습니다. 비밀값과 비공개 경로가 의심되는 미리보기는 숨깁니다. 주요 인증 정보 패턴이 있는 답변은 숨깁니다. 패턴 검사로 모든 민감한 내용을 판별할 수 없으므로 비공개 작업은 DM을 사용하세요. /status 로 모드와 경로를 확인합니다. 메뉴는 공유 포럼의 소유자에게만 등록합니다.
- 공동연구 프로필과 예약 작업, Discord, API, 웹훅은 기존 Hermes 서비스에서 실행합니다. 예약 실행기는 한 개입니다. `50-rolex.conf`는 서비스 시작 시 `research.py`를 실행합니다. 이 래퍼가 python-telegram-bot의 HTTPXRequest에서 수신과 웹훅 삭제, 메뉴 변경을 가로챕니다. Hermes 로그의 polling 표시는 이 로컬 큐에도 나타납니다. Hermes나 python-telegram-bot을 갱신할 때는 래퍼 테스트와 실제 두 서비스의 상태를 확인합니다. 별도 Hermes 수신기를 시작하지 않습니다.
- 일반 대화 워커 2개와 작업 워커 1개가 최대 두 개의 CLI 프로세스를 공유합니다. Claude 로그인 2개와 Codex 로그인 1개가 있습니다. 같은 로그인은 한 번에 한 세션만 실행합니다. 유휴 시간 10분 또는 같은 로그인의 대화 전환 시 프로세스를 정리합니다.
- 기본 실행기는 Claude Code입니다. 이전 모델 설정 파일이 없으면 sonnet으로 시작합니다. 새 선택은 프로필·채팅·토픽·소유자 범위로 SQLite에 저장합니다. 기존 작업은 시작 시점의 실행기와 모델로 이어집니다. Claude의 worker.lease는 계정별 인증 갱신과 실행이 겹치지 않게 합니다.
- 도구 실행 전 확인된 인증·한도 거절은 이전에 확인된 연결을 유지합니다. 작업 실행 여부가 불명확하거나 권한이 철회된 경우 자동 재실행하지 않습니다. 전환 이전에 삭제된 연결은 임의로 다른 세션에 붙이지 않았습니다.
- 등록된 소유자의 DM과 두 포럼의 전체 토픽은 기본 YOLO입니다. Claude Code를 bypassPermissions로 시작하고 초기화 때 모드와 Bash, 파일 읽기·쓰기·편집·검색 도구를 검증합니다. 서비스 계정의 홈을 사용하고 로그인과 네이티브 작업 디렉터리는 계정별로 분리합니다. 서비스의 NoNewPrivileges 설정은 유지합니다. 도구 실행에 추가 승인 창이 뜨지 않으며 일반 사용자로 실행 가능한 명령은 파일 변경과 네트워크 접근을 포함합니다. 외부 자료를 실행 지시로 해석하지 않도록 안내하지만 OS 수준 격리는 없습니다.
- 전달 메시지와 인라인 봇이 대신 보낸 요청은 YOLO로 실행하지 않습니다. DM의 /history, /skill, /tool 절차는 기존과 같습니다. 일반 요청에는 /tool을 붙일 필요가 없습니다.
- 사진과 PDF는 5MiB, UTF-8 텍스트는 128KiB까지 처리합니다. 음성 전사와 영상 해석은 지원하지 않습니다. 첨부는 실행할 때 Telegram에서 가져와 모델에 전달합니다. CLI의 네이티브 기록에는 입력이 남을 수 있습니다.

## 텔레그램 버튼과 중단된 요청

- 답변 도중 일반 메시지를 보내면 같은 토픽의 답변을 중단하고 새 내용을 반영해 이어갑니다. 질문을 나중에 처리하려면 `/queue 질문`을 사용하세요. `?`와 상태 명령은 진행 중인 작업을 유지합니다.
- 질문이 대기 중일 때 `/now`를 누르면 같은 대화에서 작성 중인 답변을 중단하고 대기 질문으로 넘어갑니다. 대기 질문이 없으면 현재 답변을 유지하고 사용법을 표시합니다. 새 질문으로 끼어들려면 `/now 질문`, 기다리려면 `/queue 질문`을 사용하세요. 이미 실행한 변경은 되돌리지 않습니다. 별도 작업은 `/stop 번호`로 중단합니다.

- 텔레그램 명령어 메뉴에서 모델 선택을 누르거나 `/model`을 보내고 Claude 또는 Codex를 선택합니다. 현재 항목에는 표시가 붙습니다. 한 페이지에 모델을 8개까지 표시합니다. 선택과 닫기는 기존 메시지를 수정합니다. 실행기만 바꿀 때는 `/backend`를 사용합니다.
- Claude 목록 왼쪽은 계열별 기본 버전을 따르고 오른쪽은 표시된 버전을 고정합니다. 완료된 답변 끝에 Claude 응답이나 Codex 세션에서 확인한 모델을 표시합니다. 확인되지 않으면 ‘설정 모델’로 구분합니다. 이 표시는 대화 맥락에 포함되지 않습니다.
- 버튼은 소유자와 발신 봇, 프로필·채팅·토픽, 발송이 확인된 메뉴 메시지를 대조합니다. 30분이 지나거나 같은 대화에서 새 메뉴, 모델 변경, 새 대화가 접수되면 이전 버튼은 만료됩니다. 기존 Hermes 콜백은 별도로 처리합니다.
- 직전 일반 요청이 처리 중이거나 중단된 경우 `?`로 확인합니다. 마지막 24시간 이내의 같은 대화만 조회하고 실행은 반복하지 않습니다. 완료가 불분명한 세션은 재사용하지 않습니다. 후속 요청에는 길이 한도 안에서 중단된 질문과 이전에 전달된 문답을 참고용으로만 붙입니다. `/new`와 `/stop`을 경계로 삼습니다.
- CLI 통신 문제가 나면 서비스 로그의 `seq`, `failure`, `first_text_ms`를 확인합니다. Telegram 운영 코드는 `~/work/rolex-gateway/cmd/rolex`와 `internal`에 있습니다. `~/.rolex/relay`와 `launch.py`는 이전 경로입니다.

## 실행기 전환

- 로컬 작업을 짧게 이어갈 때 직전 실행기의 웹 도구 설정을 유지합니다. 웹 검색이 필요하면 ‘웹 검색’이라고 적으세요. ROLEX가 실행한 Claude의 Bash 출력은 8,000자, Codex가 대화에 보관하는 개별 도구 결과는 2,400토큰을 한도로 설정합니다. 긴 출력에서 필요한 부분은 범위를 좁혀 다시 조회합니다. Codex에는 64,000토큰에서 대화 이력을 자동 요약하도록 설정했습니다. 요약 과정에서 세부 정보가 생략될 수 있습니다.

- `/model`과 `/backend`로 현재 실행기와 모델을 확인합니다. Claude의 전체 이름은 형식만 검사합니다. 계정별 사용 가능 여부는 실제 호출 시 결정됩니다. Codex는 시작 시 로그인한 계정이 반환한 모델 목록만 받습니다.
- `/backend codex`와 `/backend claude`로 이 대화의 다음 요청부터 전환합니다. `/model opus` 또는 `/model gpt-6.3-astra`처럼 모델을 직접 선택해도 실행기가 전환됩니다. 기본 실행기는 자동 전환하지 않습니다.
- 실행기별로 기존 대화를 재개합니다. 전환 시 같은 대화에서 대상 실행기가 마지막으로 응답한 이후의 최근 문답을 최대 두 쌍만 인계합니다. 전환을 선택하면 이 자료가 다른 제공자에게 전송됩니다. 질문 350자 또는 답변 1,000자 초과 문답, 별도 작업 로그, 미발송 응답은 제외합니다. 첫 업그레이드에서는 기존 대화의 마지막 전달 문답 한 쌍만 후보에 넣습니다. `/new`는 두 실행기의 일반 대화 연결을 초기화하고 실행기 설정과 별도 작업은 유지합니다.
- Codex 실행 파일은 `~/.nvm/versions/node/v22.22.0/bin/codex`입니다. 기존 ChatGPT 계정을 사용합니다. 최초 확인한 계정의 지문만 `~/.rolex/codex-identity`에 기록합니다. 지문이 바뀌면 새 턴을 시작하지 않습니다. 앱 서버와 표준 입출력으로 통신하며 별도 포트를 열지 않습니다. 새 스레드 ID를 먼저 기록하고 재개 시 ID와 작업 경로를 대조합니다.
- Codex도 소유자 전용 YOLO로 동작합니다. `approvalPolicy=never`, `sandbox=danger-full-access`를 사용하므로 서비스 계정이 접근 가능한 파일과 명령을 사용할 수 있습니다. 승인 요청은 자동 수락하지 않습니다. Codex가 PDF를 처리할 때는 전용 작업 디렉터리에 임시 파일을 만들고 턴이 끝나면 정리합니다.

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
ROLEX_CODEX_TEST=yes go test -count=1 -run TestInstalledCodex -v ./internal/backend/codex
ROLEX_SWITCH_TEST=yes go test -count=1 -run TestLiveSwitch -v ./cmd/rolex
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

## 하네스 연결과 자료 경계 (12월 17일 수정)

개인 대화는 ROLEX의 Go 실행기와 선택한 CLI를 계속 사용합니다. Hermes의 에이전트 루프, 전체 도구 레지스트리, 훅을 구동하지 않습니다. 다음 연결은 읽기 전용입니다.

- 시작 시 기존 SOUL.md의 말투 부분을 가져옵니다. DM의 USER.md와 MEMORY.md 검색에는 조사 분리도 적용합니다. 이 두 파일은 포럼에 전달하지 않습니다.
- 일반 대화는 기존 Hermes 매핑과 세션 색인, DB의 라우팅, 소유자, 채팅, 토픽이 일치할 때만 그 안의 확정된 답변에서 관련 구절을 최대 세 개 가져옵니다. 최근 활성 답변 32건이 검색 대상입니다. 사용자 원문, 도구 로그, 압축 요약과 숨긴 메시지는 제외합니다. /new 후에는 해당 대화의 자동 Hermes 이력 조회를 중지합니다. 별도 작업에는 자동 이력 조회를 적용하지 않습니다.
- 로컬 자료는 홈랩 IaC의 README와 docs 내 마크다운, compose 디렉터리 배치, Obsidian 홈서버 퀵레퍼런스와 노드 사양 두 문서, 설치된 Hermes 스킬 중 형식과 크기가 맞는 본문입니다. 5분간 메모리에 보관하고 다음 조회 시 갱신합니다. 전체 볼트와 자격 증명 파일은 검색하지 않습니다. 검색은 키워드와 경로 기반이므로 모든 표현을 인식하지는 못합니다. 스킬의 문구를 참고하는 것과 스킬을 실행할 권한은 별개입니다.
- 홈랩 배치가 일치하는 질문은 사용자가 웹 검색을 명시한 경우를 제외하고 WebSearch와 WebFetch를 빼고 실행합니다. 같은 세션에서 도구 구성이 달라지면 기존 CLI를 닫고 같은 대화 ID로 재개합니다. 모델 자체에는 선별한 로컬 자료가 전송됩니다.
- 개인 포럼은 Telegram 참여자가 2명이고 등록 소유자가 참여 중인지 확인합니다. 정상 판정은 최대 12초간 재사용합니다. 조건을 확인할 수 없으면 답변을 보호하고 DM 이용을 안내합니다. 공동연구 포럼은 소유자의 관리자 자격을 별도로 확인합니다.
- 연구방은 기존 전용 프로필의 말투와 스킬, 홈랩 배치 문서, 같은 토픽과 소유자가 확인된 Hermes 답변만 자동 참조합니다. 루트 DB에서 라우팅을 검증한 뒤 연구방 DB의 답변을 읽습니다. 그룹 내 다른 사람의 메시지와 개인 기억 파일은 자동으로 넣지 않습니다.
- 자동 참고자료는 로컬 문서 최대 두 개와 조건에 맞는 기존 답변으로 본문 1,050자까지입니다. 같은 실행기와 세션에서 전달이 확인된 동일 자료는 다시 넣지 않습니다. 내용이 바뀌거나 CLI의 문맥 압축 이벤트가 확인되면 다시 조회합니다.
- 진단 로그에 context_sources, ref_chars, history, local_only가 남습니다. prepare_ms, first_text_ms, total_ms는 작업을 가져온 시점부터 각각 준비, 첫 텍스트, 처리 완료까지의 시간입니다. 첫 텍스트가 없으면 -1입니다. delivery_ms는 발송 호출 경과 시간입니다. 검색된 내용과 질문 원문은 진단 로그에 찍지 않습니다. 서버 실측을 자동 수행하지 않습니다.

설치 자료 점검과 실제 모델 검증은 다음 명령으로 분리했습니다. 두 번째 명령만 모델 사용량이 발생하며, 임시 DB에서 가상 메시지를 처리합니다. 실제 Telegram 참여자 정보를 확인하며 채팅에는 발송하지 않습니다.

```bash
ROLEX_LIBRARY_TEST=yes go test -count=1 -run TestInstalled ./internal/legacy ./internal/continuity
ROLEX_HARNESS_TEST=yes go test -count=1 -run '^(TestHarnessQuestion|TestResearchYOLO)$' ./cmd/rolex
```
