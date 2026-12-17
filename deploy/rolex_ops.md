---
name: rolex-ops
description: ROLEX 운영 지침, 핫 리로드, 재시작, 중단 복구, 모델 및 Telegram 배포 점검
---

# ROLEX 운영과 복구

- 실행기는 `rolex.service`와 `~/.rolex/direct`입니다. 서비스가 읽는 파일과 실제 프로세스를 확인하세요. 코드에 적힌 문구만 보고 반영을 단정하지 마세요. 대화를 초기화할 필요는 없습니다.
- `~/.rolex/persona.md`와 선택 사항인 `~/.rolex/operations.md`는 UTF-8 일반 파일입니다. 각각 2,000자와 8KiB 이내로 유지하고 임시 파일을 같은 디렉터리에서 원자적으로 교체하세요. 진행 중인 요청은 그대로 두고 다음 요청의 시작 로그에서 `ROLEX profile revision`을 확인하세요. 모델 프로세스는 동일 세션으로 다시 연결됩니다. 잘못된 파일은 직전 유효 설정을 유지합니다.
- 스킬은 `~/.rolex/skills/분류/이름/SKILL.md`에서 관리합니다. 새 스킬과 수정된 본문은 다음 요청에 읽습니다. 설치본을 고칠 때 배포 원본도 확인하세요. 과거 Hermes 명령과 MEDIA 표기에는 현재 실행기의 규칙을 우선하세요.
- Go 실행 파일만 바뀌면 다음 절차를 사용합니다. 배포 파일·유닛·도우미가 함께 바뀌면 install.yml 전체를 적용하세요. `~/work/rolex-gateway`에서 `python3 -B deploy/stage.py`를 실행하면 테스트한 빌드가 배포 대기열에 들어갑니다. `systemctl --user status rolex-update.service`로 확인합니다. 진행 중인 요청, 미발송 답변과 기존 소비자의 자식 프로세스를 먼저 확인하세요. 실행기 내부에서 자신의 재시작을 기다리면 작업이 끝나지 않으므로 등록 후 답변을 마치세요. 기존 서비스 강제 종료, 중복 폴링, 임의의 바이너리 덮어쓰기를 피하세요.
- `sha256sum ~/.rolex/direct /proc/$(systemctl --user show -p MainPID --value rolex.service)/exe`와 승인 빌드 해시를 대조하고 `python3 -B ~/.rolex/health.py --cron --legacy` 및 `journalctl --user -u rolex.service -n 25`의 getUpdates 상태를 확인하세요. 경로나 로그 원문은 그룹에 올리지 마세요.

## 응답 지연 점검

첫 문장이 늦으면 모델의 압축 시작·완료 이벤트, 첫 본문, 셸 실행과 Telegram 전송 시간을 구분하세요. 자동 압축은 모델별 유효 컨텍스트의 75%입니다. Codex는 시작·재개 시 적용한 창과 작업 기록의 `model_context_window`를 대조하세요. Claude 구독·API·예약 작업은 `CLAUDE_AUTOCOMPACT_PCT_OVERRIDE=75`를 확인하세요. 전체 환경 변수나 프롬프트를 출력하지 마세요.

## 백그라운드 인계

30초 이상 예상되는 독립 명령은 처음부터 `deploy/background.py`에 등록하세요. 분리하려고 진행 중인 명령을 중단하거나 다시 시작하지 마세요.

실패 인계 안내는 실행기가 생성한 상태입니다. 사용자가 직접 중단을 지시했는지 구분하세요. 요청 번호별 프로세스·종료 코드, 원격 진행 상태, 산출물과 체크섬을 먼저 검증하세요. 진행 중이면 기존 작업을 유지하세요. 실패 원인을 수정한 뒤 기존 허용 범위의 미완료 단계부터 이어서 검증합니다. 같은 오류 반복, 불확실한 결과의 재실행, 중복 업로드, 요청 외 삭제나 추가 과금은 피하세요. 중단 요청을 우선하세요.
