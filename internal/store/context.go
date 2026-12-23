package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Bad context requests have not reached the CLI. Preserve the old binding.
func (s *Store) Reject(t Turn) error {
	return s.reject(t, "자료를 불러오지 못했습니다. 허용된 스킬과 섹션명 또는 프로필 설정을 확인해 주세요.")
}
func (s *Store) AccountUnavailable(t Turn) error {
	if t.Backend == "codex" {
		return s.reject(t, "Codex 계정 또는 모델을 확인할 수 없습니다. 서버에서 ~/rolex_login.sh status 로 확인해 주세요.")
	}
	if t.Backend == "agy" {
		return s.reject(t, "agy 접근 상태 또는 모델을 확인할 수 없습니다. 서버에서 ~/rolex_login.sh status 로 확인해 주세요.")
	}
	if t.Backend == "anthropic-api" {
		return s.reject(t, "Anthropic API 키 또는 모델을 확인할 수 없습니다. /backend에서 실행기를 변경할 수 있습니다.")
	}
	if t.Backend == "claude" {
		return s.reject(t, "Claude 계정을 배정하지 못했습니다. 운영자는 개인 대화의 /status 에서 한도를, 서버의 ~/rolex_login.sh status 로 인증 상태를 확인해 주세요.")
	}
	return s.reject(t, "계정 연결 또는 사용 한도를 확인해 주세요. 다른 실행기로 자동 전환하지 않았습니다.")
}
func (s *Store) reject(t Turn, msg string) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	r, e := tx.Exec(`UPDATE inbox SET state='rejected' WHERE seq=? AND scope=? AND job=? AND state='running'`, t.Seq, t.Scope.Key(), t.Job)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Stale
	}
	if e = answer(tx, t.Seq, msg); e != nil {
		return e
	}
	return tx.Commit()
}

// Supplied records only confirmed turns, not attempted or cancelled sends.
func (s *Store) Supplied(t Turn, name, digest string) (bool, error) {
	if t.Bridge != "" {
		return false, nil
	}
	var found string
	err := s.db.QueryRow(`SELECT digest FROM supplied JOIN bindings USING(native) WHERE native=? AND scope=? AND job=? AND name=?`, t.Native, t.Scope.SessionKey(), t.Job, t.SourceKey(name)).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && found == digest, err
}

// Only a proven pre-execution refusal can keep the previous confirmed session.
// An unconfirmed first session may already exist on disk and must not be reused.
func (s *Store) ProviderRefused(t Turn, limit bool) error {
	reason := "Claude 인증 갱신에 실패했습니다."
	if limit {
		reason = "Claude 사용량 한도에 도달했습니다."
	}
	if t.Backend == "anthropic-api" {
		reason = "Anthropic API 인증 또는 결제 상태를 확인해 주세요."
		if limit {
			reason = "Anthropic API 사용 한도에 도달했습니다."
		}
	}
	if t.Backend == "agy" {
		reason = "Antigravity 서버가 일시적으로 혼잡합니다(503)."
	}
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	r, e := tx.Exec("UPDATE inbox SET state='refused' WHERE seq=? AND scope=? AND job=? AND state='running'", t.Seq, t.Scope.Key(), t.Job)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Stale
	}
	if _, e = tx.Exec("DELETE FROM bindings WHERE native=? AND opened=0", t.Native); e != nil {
		return e
	}
	hint := "잠시 후 다시 요청해 주세요."
	if t.Backend == "claude" && (t.Slot == "Claude-1-new" || t.Slot == "Claude-2-new") {
		num := 1
		if t.Slot == "Claude-2-new" {
			num = 2
		}
		if limit {
			reason = fmt.Sprintf("Claude %d 사용 한도에 도달했습니다.", num)
			hint = "운영자는 개인 대화의 /status 에서 남은 한도를 확인할 수 있습니다."
		} else {
			reason = fmt.Sprintf("Claude %d 인증 갱신에 실패했습니다.", num)
			hint = fmt.Sprintf("반복되면 서버 터미널에서 ~/rolex_login.sh %d 를 실행해 주세요.", num)
		}
		if t.Job == 0 {
			hint = "다시 보내시면 사용 가능한 다른 계정을 우선합니다. " + hint
		}
	}
	if e = answer(tx, t.Seq, fmt.Sprintf("요청 #%d · %s 도구 실행 전 멈췄습니다. 이전 대화는 유지됩니다. %s", t.Seq, reason, hint)); e != nil {
		return e
	}
	return tx.Commit()
}

func (s *Store) MediaFailure(t Turn) error {
	return s.reject(t, "첨부파일을 열지 못했습니다. 20MB 이하 원본을 다시 보내거나 해당 파일에 답장해 주세요.")
}

func (s *Store) ForumUnavailable(t Turn) error {
	return s.reject(t, "포럼 이용 권한을 확인할 수 없어 요청을 보류했습니다. DM에서 다시 요청해 주세요.")
}

func (s *Store) SpeechFailure(t Turn) error {
	return s.reject(t, "음성을 인식하지 못했습니다. 소리와 파일 형식을 확인한 뒤 해당 메시지에 답장해 다시 시도해 주세요.")
}

// Recall terms stay in process. Never splice an earlier instruction into a new turn.
func (s *Store) PreviousQuestion(t Turn) string {
	if t.Job != 0 || t.Command != "" {
		return ""
	}
	var cmd, body string
	e := s.db.QueryRow(`SELECT i.cmd,CASE WHEN i.cmd IN ('','/job') AND i.state IN ('done','redirected') THEN i.body ELSE '' END
 FROM inbox i LEFT JOIN turn_order to1 USING(seq)
 WHERE i.session=? AND coalesce(to1.ord,i.seq)<? AND i.job=0 AND (i.cmd IN ('','/new','/stop') OR (i.cmd='/job' AND i.state<>'background')) AND i.state!='merged' AND i.created>=unixepoch()-3600 ORDER BY coalesce(to1.ord,i.seq) DESC LIMIT 1`, t.Scope.SessionKey(), t.orderSeq()).Scan(&cmd, &body)
	if e != nil {
		return ""
	}
	if cmd == "/job" {
		if _, handoff, ok := strings.Cut(body, "\n인계 내용 · "); ok {
			body = handoff
		} else {
			return ""
		}
	}
	if len(body) > 1000 {
		return ""
	}
	return body
}
func (s *Store) CanRecall(t Turn) bool {
	var reset bool
	return t.Job == 0 && s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM inbox i LEFT JOIN turn_order to1 USING(seq) WHERE i.session=? AND coalesce(to1.ord,i.seq)<? AND i.cmd='/new' AND i.state='done')", t.Scope.SessionKey(), t.orderSeq()).Scan(&reset) == nil && !reset
}
