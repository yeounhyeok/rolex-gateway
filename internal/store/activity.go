package store

import (
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"rolex/internal/telegram"
)

// Activity is an in-memory supplement to an authorized inbox row. It
// cannot return tool arguments, terminal output or unfinished model text.
type Activity func(seq int64) (tools int, last, started time.Time)

var progressID = regexp.MustCompile(`^(?:작업|요청)?#([1-9][0-9]*)(?:은|는|이|가)?`)
var progressText = regexp.MustCompile(`^(?:지금|현재|아까그거|그거|이거|작업|백그라운드|후속작업)*` +
	`(?:뭐하(?:니|냐|는중(?:이야|임)?|는거야|노|고있(?:어|냐|니|나요|는거야|는거임|음|어용)?)|뭐해|뭐함` +
	`|언제(?:쯤)?(?:끝(?:나|나요|남|날까|날것같아|나니|나는거야|나냐)|완료(?:돼|됨|되나|되니)?)` +
	`|얼마나(?:더)?(?:남(?:았어|았니|았나요|음|았냐)|걸(?:려|림|리니|릴까|리냐))` +
	`|어디까지(?:됐(?:어|어요|니|나요|냐|음)|했(?:어|니|냐|음)|진행됐어)` +
	`|다됐(?:어|니|냐|음)|끝났(?:어|니|냐|음)` +
	`|진행중(?:이야|인가요|이니|임)?|돌아가(?:고있어|니|냐)?|멈췄(?:어|니|냐)|살아있(?:어|니|냐)` +
	`|(?:진행)?(?:상황|상태|현황|진척도|진행률)(?:좀)?(?:알려줘|보여줘|어때)?` +
	`|eta|status|progress|whatareyoudoing|howlong(?:left)?|areyoudone|anyupdates?)$`)

func progressQuestion(in telegram.Input) (int64, bool) {
	if in.Command != "" || in.FileID != "" || in.Wait || in.Force || len(in.Text) > 300 {
		return 0, false
	}
	s := strings.TrimSpace(strings.ToLower(in.Text))
	mention := "@" + strings.ToLower(in.Scope.Bot)
	s = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, mention), mention))
	s = strings.Join(strings.Fields(s), "")
	if s == "?" || s == "??" || s == "???" || s == "？" {
		return 0, true
	}
	s = strings.TrimRight(s, "!?？！.。~")
	var id int64
	if m := progressID.FindStringSubmatch(s); m != nil {
		v, e := strconv.ParseInt(m[1], 10, 64)
		if e != nil {
			return 0, false
		}
		id, s = v, s[len(m[0]):]
	}
	return id, progressText.MatchString(s)
}

func elapsedText(seconds int64) string {
	return (time.Duration(max(int64(0), seconds)) * time.Second).String()
}

// This read and the decision not to interrupt share the intake transaction.
// A completed command may still be waiting on its parent or on a model.
func progressReply(tx *sql.Tx, scope telegram.Scope, seq, target int64, activity Activity) (string, error) {
	rows, err := tx.Query(`SELECT i.seq,i.job,i.state,i.created,coalesce(b.parent,0),b.started,b.result,b.closed,
 coalesce(p.mode,''),coalesce(p.step,0),coalesce(p.attempts,0),coalesce(p.notify,0),coalesce(m.title,''),coalesce(m.estimate,0),
 CASE WHEN b.seq IS NULL THEN i.body ELSE a.body END
 FROM inbox i LEFT JOIN background b USING(seq)
 LEFT JOIN inbox a ON a.seq=b.anchor AND a.session=i.session
 LEFT JOIN background_policy p ON p.seq=i.seq LEFT JOIN background_meta m ON m.seq=i.seq
 WHERE i.session=? AND i.seq<? AND i.state IN ('running','queued','background')
 AND i.cmd IN ('','/job','/continue','/skill') AND (?=0 OR i.seq=? OR i.job=? OR b.parent=? OR b.anchor=?)
 ORDER BY i.state='queued',i.seq DESC LIMIT 8`, scope.SessionKey(), seq, target, target, target, target, target)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	now := time.Now()
	var lines []string
	var timed bool
	for rows.Next() {
		var id, job, created, parent, step, n, estimate int64
		var start, code, closed sql.NullInt64
		var state, mode, title string
		var original sql.NullString
		var notify bool
		if err = rows.Scan(&id, &job, &state, &created, &parent, &start, &code, &closed, &mode, &step, &n, &notify, &title, &estimate, &original); err != nil {
			return "", err
		}
		phase := "대화 처리 중"
		if job != 0 {
			phase = "진행 중"
		}
		switch {
		case state == "background":
			phase = "백그라운드 시작 대기"
			if start.Valid {
				phase = "백그라운드 실행 중"
				created = start.Int64
			}
			if code.Valid {
				phase = fmt.Sprintf("백그라운드 명령 종료(%d) · 후속 처리 대기", code.Int64)
			}
			if notify && !code.Valid {
				phase += " · 성공 시 완료 알림"
			}
		case closed.Valid:
			phase = "백그라운드 후속 처리 중"
			if state == "queued" {
				phase = "백그라운드 후속 처리 대기"
			}
			if code.Valid && code.Int64 != 0 {
				phase += fmt.Sprintf(" · 종료 코드 %d", code.Int64)
			}
			created = closed.Int64
		case state == "queued":
			phase = "처리 대기"
		}
		var tools int
		var last, started time.Time
		if activity != nil && state == "running" {
			tools, last, started = activity(id)
			if !started.IsZero() {
				created = started.Unix()
			}
		}
		age := max(int64(0), now.Unix()-created)
		line := fmt.Sprintf("#%d · %s · %s", id, phase, elapsedText(age))
		if parent != 0 {
			line += fmt.Sprintf("  ↳ #%d", parent)
		}
		if state == "background" && !code.Valid && start.Valid {
			if n > 1 {
				line += fmt.Sprintf(" · %d/%d회", step, n)
			}
			switch {
			case estimate > age:
				line += fmt.Sprintf("\n명령 종료 예상 %s · 약 %s 남음", time.Unix(start.Int64+estimate, 0).In(time.FixedZone("KST", 9*3600)).Format("01/02 15:04 KST"), elapsedText(estimate-age))
				timed = true
			case mode == "steps" && step > 1 && age >= step && n <= 100000:
				line += fmt.Sprintf("\n약 %s 남음(단계 평균 추정)", elapsedText(age*(n-step+1)/(step-1)))
				timed = true
			case estimate > 0:
				line += "\n예상 시간 초과 · 아직 종료되지 않았습니다."
			}
		}
		if tools > 0 {
			line += fmt.Sprintf("\n도구 %d회", tools)
			if !last.IsZero() {
				line += " · 마지막 호출 " + elapsedText(now.Unix()-last.Unix()) + " 전"
			}
		}
		if title == "" && original.Valid {
			// Only a short user-authored subject. Never echo the private
			// handoff, log path, command line, tool output or model thoughts.
			title = strings.TrimSpace(strings.ReplaceAll(original.String, "@"+scope.Bot, ""))
			if _, question := progressQuestion(telegram.Input{Text: title, Scope: scope}); question || strings.ContainsAny(title, "\n/\\`=@") || strings.HasPrefix(title, "[") || len([]rune(title)) > 64 {
				title = ""
			}
		}
		if title != "" && !credential.MatchString(title) {
			line += "\n" + handoffField(title, 64)
		}
		lines = append(lines, line)
	}
	if err = rows.Err(); err != nil {
		return "", err
	}
	if len(lines) != 0 {
		if !timed {
			lines = append(lines, "완료 시각은 아직 미정입니다. 결과는 이 대화에 보냅니다.")
		}
		return strings.Join(lines, "\n\n"), nil
	}
	if target != 0 {
		var id int64
		var state string
		err = tx.QueryRow(`SELECT seq,state FROM inbox WHERE session=? AND seq<? AND (job=? OR seq=?) AND cmd IN ('','/job','/continue','/skill') ORDER BY seq DESC LIMIT 1`, scope.SessionKey(), seq, target, target).Scan(&id, &state)
		if err == sql.ErrNoRows {
			return "이 대화에서 조회 가능한 작업이 없습니다.", nil
		}
		if err != nil {
			return "", err
		}
		label := map[string]string{"done": "응답 처리 완료", "cancelled": "중단됨", "redirected": "다음 요청으로 인계됨", "unknown": "결과 미확인", "refused": "실행 거절", "rejected": "실행 보류"}[state]
		if label == "" {
			label = "진행 중인 작업이 없습니다."
		}
		return fmt.Sprintf("#%d · %s", id, label), nil
	}
	return "", nil
}
