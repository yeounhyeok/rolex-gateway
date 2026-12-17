# ROLEX · 2026-12-16 검증 기록

운영 전환 보류. Hermes가 텔레그램 수신 및 기존 예약 실행을 계속 담당한다. 운영 자격을 이 저장소에 복사하지 않는다.

## 확인된 범위

- 기존 봇의 소유자 DM으로 고정 본문 1건만 전송. `bin/staged-cbb4acde63ec`로 확인한 발신 전용 동작이다. getMe와 getChat 및 허용 목록을 대조하고 로컬에서 시도를 먼저 예약했다. 응답의 발신 봇, private chat, 본문, 양의 message_id를 대조했다. 이 실험을 재실행하지 않는다. 실수신이나 휴대폰 푸시가 아니다.
- 최종 스테이지 `bin/staged-76871217ea9a` SHA-256 `76871217ea9a78e5e89165d63ae01efee29efb6674b91b0a41d265284cd8c8d9`. 빌드 입력 57개 일치. lab-wsl `go test -race -count=1 -mod=readonly ./...`: 최상위 36개 통과, TestFrontProcess는 자식 전용이라 직접 실행 시 skip. go vet 통과.
- ARM 무망 재검증: `local-check`는 모의 DM 승인과 실제 uname, 임시 파일 생성·대조, 승인 재사용 거부를 검증한다. `rehearse`는 수신기 강제 종료, 상태 조회, 동시 대화, 완료 1회, 답장 연결을 검사한다. `selftest`는 네이티브 CLI 대역을 사용한다. 호스트 재부팅 후 실행 중이던 명령을 자동 재개한다는 의미가 아니다.
- 활성 예약 7건 중 6건은 현재 경로와 일치. 다른 1건은 7에서 등록했지만 명시적 199 전달이다. 현재 수신 경로 없이 과거 기록만 있으므로 발신 권한을 추론하거나 7로 바꾸지 않는다. RunOnce는 ROLEX 내 중복 방지용이다. 실제 외부 실행권 인수 및 스케줄러 루프는 미연결이다.
- 토픽 7은 세션 71개, 프로필 및 origin 일치 21개, 프로필 미기재 50개. 개별 작성자 식별 없는 공통 세션 키이므로 본문 조회를 허가하지 않는다.

## 안전한 로컬 재검증 (프로젝트 루트)

```sh
b=./bin/staged-76871217ea9a
m=private/history-9ul_r016.json
for sub in local-check rehearse selftest; do timeout 25 unshare -Urn -- "$b" "$sub" || break; done
timeout 25 unshare -Urn -- "$b" accounts check
timeout 25 unshare -Urn -- python3 -B tools/topic_inventory.py "$b" "$m" 7
timeout 30 unshare -Urn -- python3 -B tools/handover_check.py "$b" "$m"
```

마지막 도구는 진단 전용이며 상시 `activate=false`다. 종료 3은 정적 검사 후 보류, 1은 감사 자체 실패다. 현재 경로가 바뀌면 원본을 덮어쓰지 말고 새 후보를 감사한다. 정적 통과는 권한 부여가 아니다.

## 2026-12-16 후속 검증 · 작업번호와 DM 검색

- 새 ARM 스테이지 `bin/staged-bafed17ef5b3` SHA-256 `bafed17ef5b363883e326a8afdc4e1600e1de3f7693e5bf0ccfbcc1ddba6f3cb`. 입력 63개 대조, lab-wsl `go test -race -count=1 -mod=readonly -json ./...` 최상위 39 통과, TestFrontProcess 1 skip, vet 통과. 이전 단계 수치와 합산하지 않습니다.
- `/continue #1 후속 지시`는 동일 발신자·토픽의 완료 및 발신이 확정되고 열린 세션이 남은 작업에만 적용합니다. `rehearse`에서 토픽 7의 모의 작업에 답장 후 번호로도 같은 프로세스를 재사용했습니다. 워커 DB를 닫고 다시 여는 경우는 별도 ARM 테스트에서 같은 세션 및 resume 플래그로 확인했습니다. 끊어진 실행의 자동 복구는 아닙니다.
- `/history 검색어`는 `Engine.AttachHistory`를 시작 시 명시적으로 연결한 경우만 소유자 DM에 한해 허용합니다. 현재 연결한 DM 세션의 최근 64행을 대상으로 최대 3개, 각 240자까지 전송합니다. 검색어는 일회용 메모리 요청으로만 처리하고 원문은 모델에 전달하지 않습니다. 합성 SQLite와 모의 HTTP로 격리·만료·중단·재시작·봇 변경·권한 철회·DB 및 WAL 비저장을 검사했습니다. 운영 수신에는 연결하지 않았습니다.
- 실데이터는 `history-check`로 DM 경로 및 세션 메타데이터만 검증했습니다. 본문 조회와 권한 부여는 하지 않았습니다. 토픽 7은 공용 세션의 작성자를 구분할 수 없으므로 원문 이전 대신 프로젝트에 별도 인계 요약을 보관합니다. 자동 주입하지 않습니다.
- ARM에서 재현: `b=./bin/staged-bafed17ef5b3`로 위 진단을 다시 실행합니다. 추가 명령:

```sh
timeout 25 unshare -Urn -- "$b" history-check "$HOME/.hermes" "$PWD/private/history-9ul_r016.json" hermes_rolex_bot
timeout 25 unshare -Urn -- ./bin/tests-ce8819e07727 -test.run 'TestNumberedContinue|TestHistoryNoReplay' -test.v
```

## 2026-12-16 최종 격리 빌드 · 승인형 메모 버전 관리

- `bin/staged-0f321f7ad99b` SHA-256 `0f321f7ad99b4ac8a9c33b107359f5dadc1f000485a98f7f7d14ca9d6087b83d`. 빌드 입력 65개 대조. lab-wsl race 최상위 40개 통과, 자식 전용 TestFrontProcess 1개 skip, vet 통과. ARM에서 재검증한 리허설, 라우트 30개, DM 메타데이터, 계정 상태, 인격/스킬 및 토픽 메타데이터 정상. 전환은 차단 상태입니다.
- 소유자 DM의 `/tool read 12`와 `/tool revise 12 새 내용`은 각각 제안에 대한 1회 승인이 필요합니다. `12`는 수신 확인된 `note-12.txt`의 번호입니다. 같은 범위에서 작성하고 발신이 확인된 전용 메모만 허용하며, 새 번호로 저장하고 원본은 보존합니다. 내용이 달라지거나 링크·권한 이상이 있으면 차단합니다. 운영 서버의 임의 경로를 편집하는 기능은 아닙니다.
- 검증된 ARM 테스트 바이너리: `timeout 30 unshare -Urn -- ./bin/tests-dd0e6a5bb449 -test.run 'TestNumberedContinue|TestHistoryNoReplay|TestApprovedVersions|TestOwnerToolApproval|TestLocalDoesNotOverwrite' -test.v`. 기존 명령의 `b`에는 최종 격리 빌드를 지정합니다.

## 2026-12-16 두 좌석 실측 · 일반 대화와 완료 작업 재개

- 동일 입력 69개를 대조한 `bin/staged-3c11d1209d41`(3c11d1209d41f9743ff190d6e9c52cae37180a226434d3190808746ea09e0bb3), 별도 테스트 빌드 `bin/recall-1b8d0d955da3`(1b8d0d955da3fcd57a9a2cbf7f198a12101706be1308b9503c4bacbc620b7c85). 일반 빌드에는 실호출 테스트가 없다. lab-wsl race 42 pass, 자식 전용 1 skip, vet 통과. ARM 무망 리허설·30개 경로·DM 메타·승인·계정·컨텍스트 검사 통과.
- 사용자 승인 4턴을 한 번만 예약하고 `TestColdPairLive`에서 실제 Claude Code 2.1.296의 `haiku` 별칭으로 4턴 확인(7.73초). 합성 토픽과 로컬 발신 대역, 한시적 작업 DB. 좌석 1 일반 대화, 좌석 2 `/job`에 다른 임의 문자열을 입력한 뒤 두 CLI와 DB를 닫았다. DB와 풀을 다시 열어 일반 대화와 `/continue #2`로 각각 회수. 같은 계정·세션과 답안 미포함 후속 입력, 정답 일치, 사용량 4행 재개방 후 대조. 영수증 `private/native-20261216.once`(0600). **자동 재실행 금지**.
- 각 첫 턴 입력 2 + 읽기 0 + 쓰기 2,524 / 출력 4. 각 재개 턴 입력 2 + 읽기 2,179 + 쓰기 397 / 출력 13. 네 턴 합계 입력 10,208(캐시 포함), 출력 34. 작업 처리 시간은 각 1,883 / 1,822 / 1,392 / 1,417 ms. 텔레그램 왕복, 실청구, 상시 프로세스 재사용, 일반 업무 절감률 측정이 아니다.
- `tools/handover_check.py`는 현재 후보 바이너리·검증 바이너리·CLI·비공개 영수증의 체크섬과 4행을 대조해 과거 관측일만 표시한다. 로컬 증빙은 인증서나 현재 신원 증명, 실행권이 아니다. 승인 상태는 항상 false다.

## 아직 증명되지 않은 범위

실제 수신 및 공유 그룹 권한, 실모델의 연속 프로세스 다중 턴, 범용 도구, 199 목적지 및 스케줄러 단독 소유권과 롤백. 승인 전 별도 poller, 운영 전환, 추가 추론 금지.
