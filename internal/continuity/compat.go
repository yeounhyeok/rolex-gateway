package continuity

import "strings"

// Leave archived scripts and examples intact. Attach only the required runtime
// translations, including when a search selects just one line or section.
func Compatible(body string) string {
	const marker = "ROLEX 적용 규칙 · "
	body = strings.ReplaceAll(body, ".hermes/skills/", ".rolex/skills/")
	if strings.Contains(body, marker) {
		return body
	}
	var notes []string
	for _, r := range []struct{ terms, rule string }{
		{"MEDIA:|send_message", "첨부는 현재 발신 전용 폴더에 결과물만 복사. 경로 출력과 직접 발송 금지"},
		{"browser_exec|browser_vault", "브라우저는 Bash에서 Playwright 사용. 저장 로그인 도구를 가정하지 말 것"},
		{"chat_history_lookup|session_search", "이력은 python3 -B ~/.rolex/recall.py 현재요청번호 '검색어' --offset 0 사용. 같은 토픽만 검색"},
		{"skill_manage|skills_list|skill_view", "활성 스킬은 ~/.rolex/skills 의 SKILL.md를 읽고 필요한 부분만 수정"},
		{"delegate_task", "독립 조회는 셸에서 병렬 처리. 위임 도구를 가정하지 말 것"},
		{"cronjob_manage|hermes cron", "일정은 python3 -B ~/.rolex/rolex_cron.py status로 확인. 변경은 ROLEX 타이머로 처리"},
		{"web_search|web_extract", "사용 가능할 때 WebSearch 또는 WebFetch 사용"},
		{"memory(", "장기 기억은 /memory로 관리. 임의로 다른 프로필에 쓰지 말 것"},
	} {
		for _, w := range strings.Split(r.terms, "|") {
			if strings.Contains(body, w) {
				notes = append(notes, r.rule)
				break
			}
		}
	}
	if len(notes) == 0 {
		return body
	}
	return marker + strings.Join(notes, ". ") + ". 아래 옛 도구 예시보다 우선.\n" + body
}
