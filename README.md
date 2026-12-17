# ROLEX 운영 가이드

2026년 12월 17일에 기존 봇의 Telegram 수신을 Go 프로세스 한 개로 옮겼습니다. 이전 날짜의 전환 기록과 실험용 실행 경로는 현재 운영 설정과 다릅니다.

## 메시지를 처리하는 곳

- `rolex.service`가 `~/.rolex/direct direct`를 실행합니다. 이 프로세스만 Telegram에서 업데이트를 가져옵니다. 웹훅이 있거나 봇 ID가 다르면 시작하지 않습니다.
- 개인 DM과 등록된 개인 포럼에서는 소유자가 보낸 메시지만 처리합니다. 같은 포럼에서 새로 만든 토픽도 토픽별 대화를 갖습니다. 토픽 199의 기존 예약 알림은 유지됩니다. 헤르메스 접두어나 접속 장애로 처리 주체가 바뀌지 않습니다.
- Research Library 617의 모든 토픽에서 소유자와 등록된 사람 2명, 봇 2명의 요청을 ROLEX가 직접 실행합니다. ROLEX 멘션, ROLEX에 대한 답장, 명령을 받습니다. 봇은 명령에 대상 이름을 붙이세요. 예를 들어 `/status@hermes_rolex_bot`입니다. 일반 대화는 같은 토픽의 참고 자료로만 보관합니다. 다른 봇 대상 명령은 실행하지 않습니다. [Telegram 봇 간 통신 설정](https://core.telegram.org/bots/features#bot-to-bot-communication)에 따라 봇이 보낸 메시지가 전달되지 않을 수 있습니다. 같은 토픽에서 봇의 연속 호출은 최대 3회이며 연쇄 호출 사이에 8초, 동일 봇은 25초를 둡니다. 사람이 다시 요청하면 연속 횟수를 초기화합니다.
- 등록된 발신자 모두 같은 페르소나와 도구, 모델 선택, 개인 노트 검색을 사용합니다. **그룹 멤버와 봇도 서버 사용자 권한으로 파일을 읽고 변경하며 셸을 실행할 수 있습니다.** 접근할 수 있는 자격 증명과 개인 자료도 이 권한에 포함됩니다. 발신자·토픽별 세션 분리는 운영체제 권한을 제한하지 않습니다. 선택한 발췌는 Claude 또는 Codex에 전송되며 답변과 진행 내용은 그룹에서 볼 수 있습니다.
- 공동연구 포럼은 소유자의 관리자 자격과 등록 발신자의 현재 멤버십, 계정 유형을 대조합니다. 일반 대화에서는 도구 이름과 작성 중인 문장을 표시한 뒤 같은 메시지를 최종 답변으로 교체합니다. 연속된 도구는 횟수로 묶고 인수와 원본 로그는 제외합니다. 주요 인증 정보 패턴이 포함된 답변을 숨기지만 모든 민감한 내용을 식별할 수는 없습니다.
- ROLEX가 Telegram 대화와 예약 알림을 담당합니다. 중복 방지를 위해 과거 research_queue의 업데이트 번호만 확인합니다. Hermes의 Telegram·Discord 어댑터를 끄고 API와 웹훅은 유지했습니다. `50-rolex.conf`는 이전 수신기의 네트워크 폴링을 차단합니다. `60-rolex-api.conf`는 서비스 시작 시 로컬 환경 파일을 갱신한 직후 Discord 설정을 제거합니다. Vaultwarden 원본과 Discord 쪽 토큰은 변경하지 않습니다.
- 일반 대화 워커 2개와 작업 워커 1개가 최대 두 개의 CLI 프로세스를 공유합니다. Claude 로그인 2개와 Codex 로그인 1개가 있습니다. 같은 로그인은 한 번에 한 세션만 실행합니다. 유휴 시간 10분 또는 같은 로그인의 대화 전환 시 프로세스를 정리합니다.
- 기본 실행기는 Claude Code입니다. 이전 모델 설정 파일이 없으면 sonnet으로 시작합니다. 새 선택은 프로필·채팅·토픽·발신자 범위로 SQLite에 저장합니다. 기존 작업은 시작 시점의 실행기와 모델로 이어집니다. Claude의 worker.lease는 계정별 인증 갱신과 실행이 겹치지 않게 합니다.
- 도구 실행 전 확인된 인증·한도 거절은 이전에 확인된 연결을 유지합니다. 작업 실행 여부가 불명확하거나 권한이 철회된 경우 자동 재실행하지 않습니다. 전환 이전에 삭제된 연결은 임의로 다른 세션에 붙이지 않았습니다.
- 소유자의 DM과 두 포럼에서 허용된 모든 계정의 기본 모드는 YOLO입니다. Claude Code를 bypassPermissions로 시작하고 초기화 때 모드와 Bash, 파일 읽기·쓰기·편집·검색 도구를 검증합니다. 서비스 계정의 홈을 사용하고 로그인과 네이티브 작업 디렉터리는 계정별로 분리합니다. 서비스의 NoNewPrivileges 설정은 유지합니다. 도구 실행에 추가 승인 창이 뜨지 않으며 일반 사용자로 실행 가능한 명령은 파일 변경과 네트워크 접근을 포함합니다. 외부 자료를 실행 지시로 해석하지 않도록 안내하지만 OS 수준 격리는 없습니다.
- 전달 메시지와 인라인 봇이 대신 보낸 요청은 YOLO로 실행하지 않습니다. DM과 포럼에서 /skill을 사용할 수 있습니다. /history와 /tool은 DM에서 사용합니다. 일반 요청에는 /tool을 붙일 필요가 없습니다.
- 사진과 PDF는 5MiB, UTF-8 텍스트는 128KiB까지 처리합니다. 음성 전사와 영상 해석은 지원하지 않습니다. 첨부는 실행할 때 Telegram에서 가져와 모델에 전달합니다. CLI의 네이티브 기록에는 입력이 남을 수 있습니다.

## 텔레그램 버튼과 중단된 요청

- 답변 도중 일반 메시지를 보내면 같은 토픽의 답변을 중단하고 새 내용을 반영해 이어갑니다. 질문을 나중에 처리하려면 `/queue 질문`을 사용하세요. `?`와 상태 명령은 진행 중인 작업을 유지합니다.
- 질문이 대기 중일 때 `/now`를 누르면 같은 대화에서 작성 중인 답변을 중단하고 대기 질문으로 넘어갑니다. 대기 질문이 없으면 현재 답변을 유지하고 사용법을 표시합니다. 새 질문으로 끼어들려면 `/now 질문`, 기다리려면 `/queue 질문`을 사용하세요. 이미 실행한 변경은 되돌리지 않습니다. 별도 작업은 `/stop 번호`로 중단합니다.

- 텔레그램 명령어 메뉴에서 모델 선택을 누르거나 `/model`을 보내고 Claude 또는 Codex를 선택합니다. 현재 항목에는 표시가 붙습니다. 한 페이지에 모델을 8개까지 표시합니다. 선택과 닫기는 기존 메시지를 수정합니다. 실행기만 바꿀 때는 `/backend`를 사용합니다.
- Claude 목록 왼쪽은 계열별 기본 버전을 따르고 오른쪽은 표시된 버전을 고정합니다. 완료된 답변 끝에 Claude 응답이나 Codex 세션에서 확인한 모델을 표시합니다. 확인되지 않으면 ‘설정 모델’로 구분합니다. 이 표시는 대화 맥락에 포함되지 않습니다.
- 버튼은 메뉴를 요청한 사용자와 발신 봇, 프로필·채팅·토픽, 발송이 확인된 메뉴 메시지를 대조합니다. 30분이 지나거나 같은 대화에서 새 메뉴, 모델 변경, 새 대화가 접수되면 이전 버튼은 만료됩니다. 기존 Hermes 버튼은 지원하지 않습니다.
- 직전 일반 요청이 처리 중이거나 중단된 경우 `?`로 확인합니다. 마지막 24시간 이내의 같은 대화만 조회하고 실행은 반복하지 않습니다. 완료가 불분명한 세션은 재사용하지 않습니다. 후속 요청에는 길이 한도 안에서 중단된 질문과 이전에 전달된 문답을 참고용으로만 붙입니다. `/new`와 `/stop`을 경계로 삼습니다.
- CLI 통신 문제가 나면 서비스 로그의 `seq`, `failure`, `first_text_ms`를 확인합니다. Telegram 운영 코드는 `~/work/rolex-gateway/cmd/rolex`와 `internal`에 있습니다. `~/.rolex/relay`와 `launch.py`는 이전 경로입니다.

## 실행기 전환

- 로컬 작업을 짧게 이어갈 때 직전 실행기의 웹 도구 설정을 유지합니다. 웹 검색이 필요하면 ‘웹 검색’이라고 적으세요. ROLEX가 실행한 Claude의 Bash 출력은 8,000자, Codex가 대화에 보관하는 개별 도구 결과는 2,400토큰을 한도로 설정합니다. 긴 출력에서 필요한 부분은 범위를 좁혀 다시 조회합니다. Codex에는 64,000토큰에서 대화 이력을 자동 요약하도록 설정했습니다. 요약 과정에서 세부 정보가 생략될 수 있습니다.

- `/model`과 `/backend`로 현재 실행기와 모델을 확인합니다. Claude의 전체 이름은 형식만 검사합니다. 계정별 사용 가능 여부는 실제 호출 시 결정됩니다. Codex는 시작 시 로그인한 계정이 반환한 모델 목록만 받습니다.
- `/backend codex`와 `/backend claude`로 이 대화의 다음 요청부터 전환합니다. `/model opus` 또는 `/model gpt-6.3-astra`처럼 모델을 직접 선택해도 실행기가 전환됩니다. 기본 실행기는 자동 전환하지 않습니다.
- 실행기별로 기존 대화를 재개합니다. 전환 시 같은 대화에서 대상 실행기가 마지막으로 응답한 이후의 최근 문답을 최대 두 쌍만 인계합니다. 전환을 선택하면 이 자료가 다른 제공자에게 전송됩니다. 질문 350자 또는 답변 1,000자 초과 문답, 별도 작업 로그, 미발송 응답은 제외합니다. 첫 업그레이드에서는 기존 대화의 마지막 전달 문답 한 쌍만 후보에 넣습니다. `/new`는 두 실행기의 일반 대화 연결을 초기화하고 실행기 설정과 별도 작업은 유지합니다.
- Codex 실행 파일은 `~/.nvm/versions/node/v22.22.0/bin/codex`입니다. 기존 ChatGPT 계정을 사용합니다. 최초 확인한 계정의 지문만 `~/.rolex/codex-identity`에 기록합니다. 지문이 바뀌면 새 턴을 시작하지 않습니다. 앱 서버와 표준 입출력으로 통신하며 별도 포트를 열지 않습니다. 새 스레드 ID를 먼저 기록하고 재개 시 ID와 작업 경로를 대조합니다.
- Codex도 YOLO로 동작합니다. `approvalPolicy=never`, `sandbox=danger-full-access`를 사용하므로 서비스 계정이 접근 가능한 파일과 명령을 사용할 수 있습니다. 승인 요청은 자동 수락하지 않습니다. Codex가 PDF를 처리할 때는 전용 작업 디렉터리에 임시 파일을 만들고 턴이 끝나면 정리합니다.

## 운영 점검

```bash
cd ~/work/rolex-gateway
python3 -B deploy/health.py --cron --legacy
python3 -B ~/.rolex/rolex_cron.py status
systemctl --user list-timers 'rolex-cron*'
systemctl --user status rolex.service rolex-keepalive.timer --no-pager
journalctl --user -u rolex.service -n 40 --no-pager
./bin/direct schedule-audit ~/.hermes
python3 -B deploy/research.py test
python3 -B deploy/members.py
python3 -B deploy/menus.py
```

`poll.ok`에서 현재 ROLEX의 PID와 마지막 정상 처리 시각을 확인합니다. 기본 점검은 수신기만 확인합니다. `--cron`은 타이머 활성화와 최근 작업 상태를, `--legacy`는 현재 Hermes의 API와 웹훅 연결만 남았는지 확인합니다. 상태 파일의 이전 프로세스가 남긴 연결 기록은 발행 PID로 구분합니다. `accepted`는 접수, `confirmed=true`는 모델 처리 확인, `telegram delivery confirmed`는 Telegram 응답 확인입니다. 인증 거절과 중복 여부를 별도로 기록합니다. 채팅에서 `/status`로 현재 수신기와 설정 모델, 대기 건수를 확인합니다. 이 명령은 모델을 호출하지 않습니다.

`~/.rolex/research-team.json`에 등록된 Telegram ID만 공동연구 포럼에서 실행 권한을 갖습니다. 최초 등록 시에만 `deploy/members.py --enroll-current`가 현재 관리자 명단과 전체 인원, 사람과 봇 구성 및 신원을 확인한 뒤 파일을 새로 작성합니다. 인자 없이 실행하면 명단과 멤버십을 검증합니다. 이후 가입자는 자동 등록되지 않습니다. 설정 변경 시 서비스를 재시작하고 명령 메뉴는 `python3 -B deploy/menus.py --install`로 갱신합니다.

운영 설정은 권한 0600인 `~/.rolex/telegram.json`과 `account-identities`에 있습니다. 전환 시점에 봇과 사용자 및 포럼을 검증해 등록했습니다. 기존 Hermes 환경 파일의 변경이 이 설정에 자동으로 반영되지 않습니다. 봇 토큰이나 허용 범위를 바꿀 때는 두 서비스의 설정을 함께 갱신합니다. 비밀 파일을 저장소에 추가하지 않습니다.

## ROLEX 예약 작업

2026년 12월 17일 KST에 활성 작업 7개를 systemd 사용자 타이머로 옮겼습니다. `rolex.service`의 재시작은 타이머에 영향을 주지 않습니다. 기존의 완료·일시정지 작업은 그대로 보관합니다.

| 작업 | 한국 시간 기준 | 알림 토픽 |
| --- | --- | --- |
| Vaultwarden 세션 유지 | 10분마다 | 8 |
| AudioMuse 분석 감시 | 10분마다 | 7 |
| v5 step10 점검 | 30분마다 | 12927 |
| OCI 비용 감시 | 매일 09시 | 일반 |
| Watchtower 확인 | 토요일 19시 | 199 |
| 홈랩 주간 백업 | 일요일 04시 | 7 |
| n4000 업데이트 보고 | 일요일 05시 20분 | 7 |

- 실행기는 `~/.rolex/rolex_cron.py`이고 일정과 상태는 권한 0600의 `~/.rolex/cron/*.json`에 보관합니다. 작업별 `rolex-cron@<id>.timer`가 같은 ID의 서비스를 실행합니다. 작업 시작 전에 다음 시각을 저장하므로 실패 직후 같은 회차를 재실행하지 않습니다. 서버가 꺼져 여러 회차가 지났을 때는 한 번만 실행합니다.
- 스크립트 전용 작업 세 개는 모델을 호출하지 않습니다. 백업·OCI·AudioMuse는 출력 해시가 달라진 경우에만 기존 프롬프트와 관측 결과를 Sonnet에 전달합니다. 토요일 Watchtower는 기존 고정 모델을 사용합니다. CLI 계정은 대화 실행기와 같은 잠금 파일을 사용합니다. 알림은 이전 대상에 보내고 빈 출력과 무음 표시는 생략합니다.
- 기존 인프라 관리 경로인 `~/.hermes/scripts`와 시크릿·캐시를 참조합니다. Hermes의 에이전트나 크론 실행기 없이 동작합니다. 이 디렉터리와 기존 기억·이력이 필요하므로 `~/.hermes`를 삭제하지 마세요.
- 최초 이관에 사용한 `deploy/migrate_cron.py`는 기존 7개 일정 전용입니다. 이미 등록된 호스트에서는 재실행을 거부합니다. 이전 설정과 작업 백업은 `~/.local/share/rolex-backups/cron-*`에 있습니다. 작업을 복구할 때는 먼저 해당 ROLEX 타이머를 중지하고 실행 중인 서비스와 다음 시각을 확인합니다. 전체 설정을 덮어쓰면 이전 연동을 다시 켤 수 있습니다.
- `python3 -B deploy/test_rolex_cron.py`는 임시 상태와 모의 실행기를 사용합니다. 실제 월 비용 조회, 백업, 알림 발송을 하지 않습니다.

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
ROLEX_PEER_TEST=yes go test -count=1 -run TestPeerNative -v ./cmd/rolex
ROLEX_SWITCH_TEST=yes go test -count=1 -run TestLiveSwitch -v ./cmd/rolex
```

운영 빌드의 SHA-256은 `deploy/install.yml`에 고정합니다. 이 비공개 저장소의 배포 파일을 기준으로 사용합니다. 기존 설치가 있는 arm2에서 `ansible-playbook -i localhost, deploy/install.yml`로 적용합니다. 스크립트만 바뀌면 `-e force_deploy=true`가 필요합니다. 기존 서비스와 계정이 없는 새 호스트용 설치 프로그램은 포함하지 않습니다.

## 전환 복구

Telegram 실행기 백업은 `~/.local/share/rolex-backups/direct-20261217` 아래에 있습니다. 설치 도중 상태 점검이 실패하면 직전 바이너리와 서비스 파일을 복구합니다. 이전 Hermes 중계기로 돌아가는 `activate.py --rollback`은 Telegram 어댑터를 끄기 전의 절차입니다. 현재 운영본 복구에는 직전 ROLEX 바이너리와 서비스 파일을 사용하고 최신 DB와 예약 기록은 유지하세요.

## 연구방 멘션과 토픽 기록

- `@hermes_rolex_bot` 문자 태그, Telegram 사용자 ID 멘션, 해당 봇의 링크 멘션, 사진 설명, ROLEX에 대한 답장을 처리합니다. 메시지를 수정해 태그를 붙여도 인식하며 이미 접수한 요청은 재실행하지 않습니다. 전달 메시지와 익명 발신자는 셸 작업을 시작할 수 없습니다.
- ROLEX가 수신한 사람과 봇의 텍스트 및 캡션, 성공적으로 보낸 일반 답변을 같은 연구방·토픽에 한정해 SQLite의 `topic_lines`에 저장합니다. 최근 30일 자료만 읽고, 다음 기록 시 오래된 자료와 토픽별 2,000건 초과분을 정리합니다. Telegram에서 삭제한 메시지가 로컬 기록에 남을 수 있습니다.
- 일반 발언은 작업 큐에 넣지 않습니다. 답장 대상과 최근 발언, 질문과 관련된 이전 발언을 인용으로 전달합니다. 일반 질의는 약 12,000자, 대화 회상 요청은 약 48,000자를 우선 선별합니다. 실행기는 진행 중인 요청의 번호로 `deploy/read_topic.py`를 호출해 같은 토픽의 앞선 발언을 검색하거나 페이지별로 읽습니다. 같은 실행기에 이미 전달한 일반 인용은 재사용합니다.
- `deploy/import_topics.py`는 이전 연구방 데이터에서 Telegram 메시지 번호가 있는 사용자 발언만 확인합니다. `--apply`는 중복을 건너뜁니다. 저장되지 않았던 예전 메시지는 복원하지 못합니다.

## 스킬과 자동 참고자료

- `deploy/import_skills.py`는 최초 한 번 기본 프로필과 공동연구 프로필의 활성 스킬 디렉터리 175개를 `~/.rolex/skills`로 복사합니다. 보관본과 백업은 제외합니다. 이후 스킬 변경은 ROLEX 경로에서 관리합니다. 새 경로를 추가하면 서비스 재시작 시 직접 호출 목록에 들어갑니다.
- 스킬을 직접 호출하려면 첫 줄에 `/skill 분류/이름`, 다음 줄에 작업 내용을 적습니다. 분류가 없는 스킬은 이름만 사용합니다. `::섹션명`으로 특정 절을 지정할 수 있습니다. 운영 프로필은 최대 256KiB인 원문에서 본문을 읽습니다. 스킬에 포함된 외부 서비스와 도구의 동작은 별도로 확인해야 합니다.
- `ROLEX_SKILLS_TEST=yes go test -count=1 -run TestInstalledSkillInventory ./cmd/rolex`가 설치된 스킬을 읽기 전용으로 검사합니다. `python3 -B deploy/test_topic.py`는 임시 데이터베이스에서 토픽 조회를 검증합니다. `ROLEX_TOPIC_TEST=yes go test -count=1 -run TestPeerNative ./cmd/rolex`는 모의 발언을 실제 Claude와 Codex에 전달하며 Telegram으로 발송하지 않습니다.


- 시작할 때 모든 대화가 `~/.rolex/persona.md`와 기존 SOUL.md의 말투 부분을 읽습니다. 공동연구 멤버의 1인칭 표현을 운영자 프로필과 구분합니다.
- Obsidian 마크다운, SKILL.md, USER.md, MEMORY.md를 로컬 메모리에 색인합니다. 30초가 지나면 다음 조회 때 변경을 반영합니다. 숨김·보관·자격 증명 경로와 심볼릭 링크를 제외합니다. 파일당 512KiB, 전체 48MiB와 5,000건 한도가 있습니다.
- 개인 자료를 묻거나 노트 제목이 일치하면 위키 링크를 두 단계까지 따라가며 검색어가 맞는 문서에서 관련 줄을 골라 원문 순서로 제공합니다. 일반 질의는 최대 3건, 상세 질의는 최대 10건을 고릅니다. 나이는 한국 날짜를 기준으로 계산하고 학년에는 최신 기록의 기준 월을 붙입니다. 같은 시점의 기록이 다르면 불일치를 표시합니다. Obsidian 원본은 그대로 둡니다.
- 홈랩 배치와 스킬은 별도로도 검색합니다. 관련 자료가 있으면 명시적 웹 검색 요청을 제외하고 로컬 자료를 우선합니다. 자동 참고자료는 일반 요청에서 최대 8,000자, 상세·분석 요청에서 최대 48,000자입니다. 발췌로 부족하면 실행기가 원문과 연결 문서를 이어서 읽을 수 있습니다. 같은 실행기 세션에 전달한 동일 내용은 재사용합니다. 모델이 직접 실행하는 도구의 입출력은 이 한도에 포함되지 않습니다.
- 기존 Hermes 이력은 소유자와 채팅, 토픽, 라우팅이 일치하는 확정 답변만 참조합니다. 등록 멤버에게 소유자의 이전 세션을 이어 붙이지 않습니다. `/new` 후에는 해당 대화의 자동 이력 조회를 중지합니다.
- 개인 포럼은 참여자가 두 명이고 소유자가 참여 중인지 확인합니다. 그룹 검증 성공 결과는 최대 12초 동안 재사용합니다.
- 진단 로그에 context_sources, ref_chars, history, local_only가 남습니다. prepare_ms, first_text_ms, total_ms는 작업을 가져온 시점부터 각각 준비, 첫 텍스트, 처리 완료까지의 시간입니다. 첫 텍스트가 없으면 -1입니다. delivery_ms는 발송 호출 경과 시간입니다. 검색된 내용과 질문 원문은 진단 로그에 찍지 않습니다. 서버 실측을 자동 수행하지 않습니다.

설치 자료 점검과 실제 모델 검증은 다음 명령으로 분리했습니다. 두 번째 명령만 모델 사용량이 발생하며, 임시 DB에서 가상 메시지를 처리합니다. 실제 Telegram 참여자 정보를 확인하며 채팅에는 발송하지 않습니다.

```bash
ROLEX_LIBRARY_TEST=yes go test -count=1 -run TestInstalled ./internal/legacy ./internal/continuity
ROLEX_HARNESS_TEST=yes go test -count=1 -run '^(TestHarnessQuestion|TestResearchYOLO)$' ./cmd/rolex
```
