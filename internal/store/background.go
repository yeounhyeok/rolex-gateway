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
	err = tx.QueryRow(`SELECT i.state,i.body,b.result FROM inbox i JOIN background b USING(seq)
 WHERE i.seq=? AND b.token=? AND b.closed IS NULL`, task.Seq, task.Token).Scan(&state, &after, &result)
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
		} else {
			instruction := "결과를 검증한 뒤 아래 후속 작업만 진행하세요. 완료된 명령을 반복하지 마세요."
			if result.Int64 != 0 {
				instruction = "실패 원인과 남은 결과만 확인해 보고하세요. 성공 후 단계나 자동 재실행은 진행하지 마세요."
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
