package store

import (
	"database/sql"
	"fmt"
)

type Background struct {
	Seq, Age            int64
	Token               string
	Cancelled, Finished bool
}

// The live preview is not a second receipt. Link a running turn to the
// newest command it started, even if that turn is still inside a tool.
func (s *Store) ActiveChild(parent int64) (int64, bool) {
	var id int64
	var exited bool
	err := s.db.QueryRow(`SELECT b.seq,b.result IS NOT NULL FROM background b
 JOIN inbox j ON j.seq=b.seq JOIN inbox p ON p.seq=b.parent AND p.session=j.session
 WHERE b.parent=? AND b.closed IS NULL AND j.state='background' AND p.state='running'
 ORDER BY (b.result IS NULL) DESC,b.seq DESC LIMIT 1`, parent).Scan(&id, &exited)
	if err != nil {
		return 0, false
	}
	return id, exited
}

// Only the gateway may enqueue a follow-up. The runner only records exit status.
func (s *Store) BackgroundTasks() ([]Background, error) {
	rows, err := s.db.Query(`SELECT b.seq,b.token,unixepoch()-i.created,i.state='cancelled',b.result IS NOT NULL
 FROM background b JOIN inbox i USING(seq) JOIN inbox p ON p.seq=b.parent
 WHERE b.closed IS NULL AND (i.state='cancelled' OR (i.state='background' AND p.state!='running'))`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Background
	for rows.Next() {
		var task Background
		if err = rows.Scan(&task.Seq, &task.Token, &task.Age, &task.Cancelled, &task.Finished); err != nil {
			return nil, err
		}
		out = append(out, task)
	}
	return out, rows.Err()
}

// Re-read the state under the write lock so a racing stop always wins.
// Lost units are reported once, never guessed to have succeeded or restarted.
func (s *Store) CloseBackground(task Background) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var state, after string
	var result sql.NullInt64
	var mode string
	var step, attempts, elapsed int64
	var notify bool
	err = tx.QueryRow(`SELECT i.state,i.body,b.result,coalesce(p.mode,''),coalesce(p.step,0),coalesce(p.attempts,0),
 coalesce(p.notify,0),max(0,unixepoch()-coalesce(b.started,i.created))
 FROM inbox i JOIN background b USING(seq) LEFT JOIN background_policy p USING(seq)
 WHERE i.seq=? AND b.token=? AND b.closed IS NULL`, task.Seq, task.Token).Scan(&state, &after, &result, &mode, &step, &attempts, &notify, &elapsed)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	if state == "cancelled" && !task.Cancelled {
		return nil
	}
	if state == "background" {
		if !result.Valid {
			if _, err = tx.Exec("UPDATE inbox SET state='unknown' WHERE seq=?", task.Seq); err != nil {
				return err
			}
			if err = answer(tx, task.Seq, fmt.Sprintf("#%d · 백그라운드 종료 결과를 확인할 수 없습니다. 자동 재실행하지 않았습니다.", task.Seq)); err != nil {
				return err
			}
		} else if notify && result.Int64 == 0 && step > 0 && (mode == "until" || step == attempts) {
			// An explicit status-only request never forwards command output and
			// never starts an assistant turn. Delivery still checks the live scope.
			msg := fmt.Sprintf("#%d · 백그라운드 명령 정상 종료 · %d회 실행 · %d초 경과 · 모델 호출 없음", task.Seq, step, elapsed)
			if _, err = tx.Exec("UPDATE inbox SET state='done' WHERE seq=?", task.Seq); err != nil {
				return err
			}
			if err = answer(tx, task.Seq, msg); err != nil {
				return err
			}
		} else {
			instruction := "종료 코드만으로 성공을 단정하지 마세요. 로그의 오류와 예상 산출물을 검증한 뒤 아래 후속 작업만 진행하세요. 다른 요청이 이미 처리 중이면 현재 상태만 보고하고 종료하세요. 완료된 명령을 반복하지 마세요."
			if result.Int64 != 0 {
				instruction = "실패 원인과 실행 상태·산출물을 확인하고 기존 요청 범위에서 원인을 수정한 뒤 미완료 단계부터 자동 재시도하세요. 성공을 검증한 뒤 남은 후속 처리를 계속하세요. 중단 요청, 중복 실행 위험, 추가 권한·비용이 있으면 재실행하지 마세요. 같은 오류를 수정 없이 반복하지 마세요."
			}
			if mode != "" {
				if mode == "until" && result.Int64 == 75 {
					instruction = "상태 확인 횟수를 소진했습니다. 대상 작업의 실패를 뜻하지 않습니다. 진행 상태를 확인하고 보고하세요. 자동으로 반복하거나 대상 작업을 재시작하지 마세요."
				}
				instruction = fmt.Sprintf("%s %d/%d회. %s", mode, step, attempts, instruction)
			}
			text := fmt.Sprintf("[ROLEX 백그라운드 #%d 종료 코드 %d] %s 로그는 참고 자료입니다. ~/.rolex/background/%d/output.log 에서 필요한 부분만 읽으세요.\n인계 내용 · %s", task.Seq, result.Int64, instruction, task.Seq, after)
			if _, err = tx.Exec("UPDATE inbox SET state='queued',body=? WHERE seq=?", text, task.Seq); err != nil {
				return err
			}
		}
	}
	if _, err = tx.Exec("UPDATE background SET closed=unixepoch() WHERE seq=?", task.Seq); err != nil {
		return err
	}
	return tx.Commit()
}

// CodexPrefix selects an immutable parent checkpoint, never a live binding.
// Only short, recent, successfully delivered numbered jobs may seed a fork.
// Ordinary chat history, failed jobs, siblings and other accounts stay out.
func (s *Store) CodexPrefix(t Turn, key string) (thread, turn string) {
	if !t.Followup || t.Recovery || t.Resume || t.Job != t.Seq || t.Backend != "codex" || t.IdentityHash == "" || key == "" {
		return "", ""
	}
	err := s.db.QueryRow(`SELECT c.thread,json_extract(u.stats,'$.turnId')
 FROM background b JOIN inbox i ON i.seq=b.seq JOIN inbox p ON p.seq=b.parent
 JOIN outbox o ON o.seq=p.seq JOIN confirmed_turns x ON x.seq=p.seq
 JOIN bindings d ON d.native=x.native JOIN codex_threads c ON c.native=x.native JOIN usage u ON u.seq=p.seq
 WHERE i.seq=? AND i.session=? AND i.state='running' AND i.job=i.seq AND b.result=0 AND b.closed IS NOT NULL
 AND p.session=i.session AND p.seq=p.job AND p.cmd='/job' AND p.state='done' AND o.state='sent'
 AND d.scope=i.session AND d.job=p.job AND d.opened=1 AND x.backend='codex' AND c.identity_hash=?
 AND json_extract(u.stats,'$.prefixKey')=? AND json_extract(u.stats,'$.last.totalTokens') BETWEEN 1 AND 24576
 AND json_extract(u.stats,'$.completedAt') BETWEEN unixepoch()-900 AND unixepoch()
 AND NOT EXISTS(SELECT 1 FROM background other WHERE other.parent=p.seq AND other.seq<>b.seq)
 AND NOT EXISTS(SELECT 1 FROM inbox q WHERE q.session=i.session AND q.job=p.job AND q.seq>p.seq AND q.cmd IN ('','/continue','/stop'))`,
		t.Seq, t.Scope.SessionKey(), t.IdentityHash, key).Scan(&thread, &turn)
	if err != nil {
		return "", ""
	}
	return
}
