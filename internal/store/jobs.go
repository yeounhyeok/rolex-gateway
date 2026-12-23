package store

import (
	"database/sql"
	"fmt"
	"rolex/internal/telegram"
	"strconv"
	"strings"
)

const cannotResume = "이 대화에서 이어갈 수 있는 완료 작업이 아닙니다. /jobs 로 확인해 주세요."

// Only actual turns count, never /stop, previous receipts or lookup commands.
func jobStatus(tx *sql.Tx, key, arg string) (string, error) {
	var id int64
	var e error
	if arg != "" {
		id, e = strconv.ParseInt(arg, 10, 64)
		if e != nil || id <= 0 {
			return "", telegram.Denied
		}
	}
	rows, e := tx.Query(`WITH rows_with_id AS (SELECT CASE WHEN b.seq IS NOT NULL THEN i.seq ELSE i.job END AS id,i.seq,i.state,i.created FROM inbox i LEFT JOIN background b USING(seq) WHERE i.session=? AND (i.job>0 OR b.seq IS NOT NULL) AND i.cmd IN ('/job','','/continue')), turns AS (SELECT id,seq,state,created,row_number() OVER(PARTITION BY id ORDER BY CASE state WHEN 'running' THEN 0 WHEN 'queued' THEN 1 ELSE 2 END,seq DESC) AS n FROM rows_with_id WHERE (?=0 OR id=?)) SELECT id,state,max(0,unixepoch()-created),coalesce(p.step,0),coalesce(p.attempts,0),coalesce(p.notify,0) FROM turns LEFT JOIN background_policy p USING(seq) WHERE n=1 ORDER BY (state IN ('running','queued','background')) DESC,seq DESC LIMIT 6`, key, id, id)
	if e != nil {
		return "", e
	}
	defer rows.Close()
	labels := map[string]string{"background": "백그라운드 실행 중 · 종료 후 자동 후속 처리", "running": "진행 중", "queued": "대기 중", "unknown": "결과 미확인 · 자동 재실행 안 함", "blocked": "권한 확인 필요", "cancelled": "중단됨", "rejected": "실행 보류", "refused": "모델 인증 또는 한도 확인 필요", "done": "완료"}
	var lines []string
	for rows.Next() {
		var job, age, step, attempts int64
		var notify bool
		var state string
		if e = rows.Scan(&job, &state, &age, &step, &attempts, &notify); e != nil {
			return "", e
		}
		label := labels[state]
		if label == "" {
			label = "상태 미확인"
		}
		if state == "background" && notify {
			label = "백그라운드 실행 중 · 성공 시 완료 알림"
		}
		line := fmt.Sprintf("#%d · %s", job, label)
		if state == "background" && attempts > 1 {
			line += fmt.Sprintf(" · %d/%d회", step, attempts)
		}
		if state == "running" || state == "queued" || state == "background" {
			line += fmt.Sprintf(" · 접수 후 %d초", age)
		}
		lines = append(lines, line)
	}
	if e = rows.Err(); e != nil {
		return "", e
	}
	if len(lines) == 0 {
		return "이 대화에서 조회 가능한 작업이 없습니다.", nil
	}
	return strings.Join(lines, "\n"), nil
}
