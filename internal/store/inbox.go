// Package store keeps gateway state separate from the legacy read-only database.
package store

import (
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/google/uuid"
	_ "modernc.org/sqlite"
	"net/url"
	"os"
	"path/filepath"
	"rolex/internal/telegram"
	"strconv"
	"strings"
	"syscall"
	"time"
)

//go:embed schema.sql
var schema string
var Stale = errors.New("no matching active turn")

// Replace only at authorized delivery time. Never persist account quotas.
const QuotaPrivate = "계정 한도는 운영자 DM과 개인 포럼에서 확인할 수 있습니다."
const QuotaPending = "🔋 Claude · Codex · agy 한도 조회 중…"

type Store struct {
	db   *sql.DB
	lock *os.File
}
type Action struct {
	CollectFor                  time.Duration
	Seq, Job, StopLane, StopSeq int64
	Duplicate, Stop, Ignored    bool
	StopActive                  bool
	Queued                      bool // plain chat text waiting for its turn
}
type Turn struct {
	Segment
	LastUsage              json.RawMessage
	Retained               map[[32]byte]bool
	Learn, Tools, Recovery bool
	Followup               bool // first assistant turn after a background command exits
	Skill, Question        string
	Instructions, Revision string
	Effort                 string
	Export                 string
	Alternate              bool
	Plan                   Plan
	ModelLabel             string
	ContextWindow          int64
	Failure                string
	Compacted              bool
	ToolEvents             int
	ElapsedMS              int64
	Backend, Model, Thread string // Thread is the Codex thread or Antigravity conversation
	PromptHash             string // guide digest the Antigravity conversation already holds
	LocalOnly              bool
	Seq, Job, Source, Ord  int64
	Scope                  telegram.Scope
	Text, Native, Command  string
	Slot, IdentityHash     string
	Supplied               map[string]string
	Resume                 bool
	FileID, FileType       string
	Merged                 []int64 // queued chat messages folded into this turn
	backgroundRead         []int64
}

func (t Turn) orderSeq() int64 {
	if t.Ord > 0 {
		return t.Ord
	}
	return t.Seq
}

func assignOrder(tx *sql.Tx, seq int64) (int64, error) {
	var ord int64
	if err := tx.QueryRow(`SELECT max(coalesce((SELECT max(ord) FROM turn_order),0),coalesce((SELECT max(seq) FROM inbox WHERE state NOT IN ('queued','background') AND seq<>?),0))+1`, seq).Scan(&ord); err != nil {
		return 0, err
	}
	if ord < seq {
		ord = seq
	}
	if _, err := tx.Exec(`INSERT INTO turn_order(seq,ord) VALUES(?,?) ON CONFLICT(seq) DO UPDATE SET ord=excluded.ord`, seq, ord); err != nil {
		return 0, err
	}
	return ord, nil
}

func Open(dir string) (*Store, error) {
	if !filepath.IsAbs(dir) {
		return nil, errors.New("absolute state directory required")
	}
	if e := os.MkdirAll(dir, 0700); e != nil {
		return nil, e
	}
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("private state directory required")
	}
	f, e := os.OpenFile(filepath.Join(dir, "gateway.lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, e
	}
	path := filepath.Join(dir, "rolex.db")
	if i, err := os.Lstat(path); err == nil && !i.Mode().IsRegular() {
		f.Close()
		return nil, errors.New("invalid state file")
	}
	u := url.URL{Scheme: "file", Path: path, RawQuery: "_pragma=foreign_keys(1)&_pragma=busy_timeout(3000)&_pragma=synchronous(FULL)&_txlock=immediate"}
	db, e := sql.Open("sqlite", u.String())
	if e != nil {
		f.Close()
		return nil, e
	}
	db.SetMaxOpenConns(1)
	s := &Store{db, f}
	e = s.migrateSessionColumn()
	if e == nil {
		_, e = db.Exec("PRAGMA journal_mode=WAL;\n" + schema + `BEGIN IMMEDIATE;
 UPDATE inbox SET state='expired' WHERE (cmd='/tool' AND state='proposed') OR (cmd='/approve' AND state='queued');
 INSERT OR IGNORE INTO outbox(seq,body) SELECT seq,'작업 도중 중단되어 결과를 확인할 수 없습니다. 다시 실행하지 않았습니다.' FROM inbox WHERE cmd='/approve' AND state='running';
 UPDATE outbox SET state='blocked' WHERE state='pending' AND seq IN (SELECT seq FROM inbox WHERE cmd='/tool' AND state='expired');
 UPDATE outbox SET state='restart_ready' WHERE state='restart_wait';
 UPDATE scheduled_runs SET state='unknown' WHERE state='running';
 INSERT OR IGNORE INTO outbox(seq,body) SELECT seq,printf('#%d · 실행기가 중단되어 결과를 확인할 수 없습니다. 중복 실행을 막기 위해 멈췄습니다.',coalesce(nullif(job,0),seq)) FROM inbox WHERE (job>0 OR cmd='/job') AND state='running';
 DELETE FROM bindings WHERE (scope,job) IN (SELECT session,job FROM inbox WHERE state='running' AND cmd<>'/approve');
 UPDATE inbox SET state='unknown' WHERE state='running'; UPDATE outbox SET state='unknown' WHERE state='sending';UPDATE progress SET state='unknown' WHERE state='sending';COMMIT;`)
	}
	if e == nil {
		e = s.migrateProviders()
	}
	if e == nil {
		e = s.migrateSession()
	}
	if e != nil {
		s.Close()
		return nil, e
	}
	return s, nil
}
func (s *Store) Close() { s.db.Close(); s.lock.Close() }
func answer(tx *sql.Tx, seq int64, body string) error {
	_, e := tx.Exec(`INSERT INTO outbox(seq,body) VALUES(?,?)`, seq, body)
	return e
}
func (s *Store) Accept(in telegram.Input) (Action, error) {
	return s.AcceptWithActivity(in, nil)
}

func (s *Store) AcceptWithActivity(in telegram.Input, activity Activity) (Action, error) {
	var a Action
	key := in.Scope.Key()
	skey := in.Scope.SessionKey()
	tx, e := s.db.Begin()
	if e != nil {
		return a, e
	}
	defer tx.Rollback()
	r, e := tx.Exec(`INSERT INTO inbox(bot,uid,scope,session,cmd,body,src,state) VALUES(?,?,?,?,?,?,?,'queued') ON CONFLICT(bot,uid) DO NOTHING`, in.Scope.Bot, in.UpdateID, key, skey, in.Command, in.Text, in.MessageID)
	if e != nil {
		return a, e
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return Action{Duplicate: true}, nil
	}
	a.Seq, e = r.LastInsertId()
	if e != nil {
		return a, e
	}
	if in.FileID != "" {
		if _, e = tx.Exec("INSERT INTO attachment VALUES(?,?,?)", a.Seq, in.FileID, in.FileType); e != nil {
			return a, e
		}
	}
	state := "queued"
	reply := ""
	switch in.Command {
	case "/memory":
		state = "done"
		if reply, e = memoryCommand(tx, in, a.Seq); e != nil {
			return a, e
		}
		if _, e = tx.Exec("UPDATE inbox SET body='' WHERE seq=?", a.Seq); e != nil {
			return a, e
		}
	case "/history":
		// A ticket only. Never persist the search term or the returned text.
		if in.Text != "" || in.ReplyID != 0 {
			return a, telegram.Denied
		}
		state = "done"
		reply = "조회 요청이 만료되었습니다."
	case "/continue":
		id, body, ok := telegram.Continuation(in.Text)
		if !ok || in.ReplyID != 0 {
			return a, telegram.Denied
		}
		// Do not reveal whether a number belongs to a different sender/topic.
		var allowed bool
		e = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM inbox i JOIN outbox o USING(seq)
            JOIN bindings b ON b.scope=i.session AND b.job=i.job
            WHERE i.session=? AND i.job=? AND i.state='done' AND o.state='sent' AND b.opened=1
            AND i.seq=(SELECT max(seq) FROM inbox WHERE session=? AND job=? AND state!='refused' AND cmd IN ('','/job','/continue')))`, skey, id, skey, id).Scan(&allowed)
		if e != nil {
			return a, e
		}
		if !allowed {
			state = "rejected"
			reply = cannotResume
		} else {
			a.Job = id
			if _, e = tx.Exec(`UPDATE inbox SET body=? WHERE seq=?`, body, a.Seq); e != nil {
				return a, e
			}
		}
	case "/tool":
		state = "proposed"
		reply = "개인 작업 공간에서 다음 작업을 한 번 실행합니다. 5분 이내에 이 메시지에 /approve 또는 /deny 로 답장해 주세요.\n" + in.Text
	case "/approve", "/deny":
		var id int64
		var request string
		e = tx.QueryRow(`SELECT i.seq,i.body FROM inbox i JOIN outbox o USING(seq) WHERE i.scope=? AND i.cmd='/tool' AND i.state='proposed' AND i.created BETWEEN unixepoch()-300 AND unixepoch() AND o.state='sent' AND o.sent_id=?`, key, in.ReplyID).Scan(&id, &request)
		if errors.Is(e, sql.ErrNoRows) {
			state = "rejected"
			reply = "만료되었거나 확인할 수 없는 요청입니다."
		} else if e != nil {
			return a, e
		} else {
			if _, e = tx.Exec(`UPDATE inbox SET state='closed' WHERE seq=?`, id); e != nil {
				return a, e
			}
			if in.Command == "/deny" {
				state = "done"
				reply = "실행하지 않았습니다."
			} else {
				if _, e = tx.Exec(`UPDATE inbox SET body=?,created=(SELECT created FROM inbox WHERE seq=?) WHERE seq=?`, request, id, a.Seq); e != nil {
					return a, e
				}
			}
		}
	case "/job":
		a.Job = a.Seq
	case "":
		if in.ReplyID != 0 {
			e = tx.QueryRow(`SELECT i.job FROM inbox i JOIN (SELECT seq,sent_id FROM outbox WHERE state IN ('sent','restart_wait','restart_ready') UNION ALL SELECT seq,sent_id FROM progress WHERE state IN ('sent','retired')) o USING(seq) WHERE i.session=? AND o.sent_id=? AND ((i.job=0 AND i.state IN ('queued','redirected') AND i.cmd='') OR (i.cmd IN ('','/job','/skill','/continue') AND i.state IN ('running','done')) OR (i.job=0 AND i.state IN ('refused','unknown','rejected')) OR (i.job=0 AND i.state='done' AND i.cmd IN ('/status','/usage','/jobs','/model','/backend','/new','/restart','/stop','/now','/help','/start')))`, skey, in.ReplyID).Scan(&a.Job)
			if errors.Is(e, sql.ErrNoRows) {
				state = "rejected"
				reply = "이 대화에서 확인할 수 없는 답장입니다."
			} else if e != nil {
				return a, e
			}
		}
		if target, ok := progressQuestion(in); state == "queued" && ok {
			if target == 0 {
				target = a.Job
			}
			if reply, e = progressReply(tx, in.Scope, a.Seq, target, activity); e != nil {
				return a, e
			}
			if reply == "" && target == 0 {
				if reply, e = interruptionStatus(tx, skey, a.Seq); e != nil {
					return a, e
				}
				if reply == "" && strings.Trim(strings.TrimSpace(strings.ReplaceAll(strings.ToLower(in.Text), "@"+strings.ToLower(in.Scope.Bot), "")), "?？") != "" {
					reply = "이 대화에서 지금 진행 중인 요청은 없습니다. /jobs 에서 최근 작업을 확인할 수 있습니다."
				}
			}
			if reply != "" {
				state = "done"
				if _, e = tx.Exec("UPDATE inbox SET cmd='/status' WHERE seq=?", a.Seq); e != nil {
					return a, e
				}
			}
		}
		a.Queued = state == "queued"
	case "/now":
		// A menu tap applies to an already queued chat. Never submit an empty
		// prompt or cancel an answer if its replacement has already started.
		state = "done"
		var waiting bool
		e = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM inbox WHERE session=? AND job=0 AND cmd='' AND state='queued' AND seq<?)`, skey, a.Seq).Scan(&waiting)
		if e != nil {
			return a, e
		}
		if !waiting {
			reply = "대기 중인 질문이 없습니다. 바로 끼어들려면 /now 뒤에 질문을 적어 주세요. 중단만 하려면 /stop 을 사용하세요."
		} else {
			reply = "대기 중인 질문을 이어서 처리합니다."
			a.Stop, e = interruptChat(tx, skey, a.Seq)
			if e != nil {
				return a, e
			}
			if a.Stop {
				a.StopActive = true
				reply = "현재 답변을 중단하고 대기 중인 질문으로 넘어갑니다."
			}
		}
	case "/help", "/start":
		state = "done"
		reply = "ROLEX · /reasoning 추론 강도 · /default 내 기본 모델 · /history 검색어 · /memory 기억 관리\n/backend 실행기 · /model 모델 확인 및 변경 · /new 새 대화 · /restart 작업 후 ROLEX 재시작(대화 유지) · /stop 중단 · /job 작업 · /jobs 백그라운드 포함 목록 · /status 남은 한도 · /usage 토큰 사용량 · /continue #번호 요청 · /queue 질문 대기\n메시지를 보내면 진행 중인 답변에 바로 반영합니다. /now 로 대기 질문을 바로 처리합니다."
	case "/restart":
		if in.Text != "" || in.FileID != "" || in.FromPicker {
			return a, telegram.Denied
		}
		state = "done"
		reply = "🔄 ROLEX 시스템 · 재시작 접수\n진행 중인 작업과 답변 전송을 마치고 재시작합니다. 수신이 복구되면 이 대화에 알려 드립니다."
	case "/usage":
		if in.Reply == "" || in.Text != "" {
			return a, telegram.Denied
		}
		state, reply = "done", in.Reply
	case "/jobs", "/status":
		if in.Command == "/status" && in.Text == "" && (in.Reply == QuotaPending || in.Reply == QuotaPrivate) {
			state, reply = "done", in.Reply
			break
		}
		if in.Command == "/jobs" {
			reply, e = progressReply(tx, in.Scope, a.Seq, 0, activity)
		} else if in.Text != "" {
			if id, err := strconv.ParseInt(in.Text, 10, 64); err == nil && id > 0 {
				reply, e = progressReply(tx, in.Scope, a.Seq, id, activity)
			}
		}
		if reply == "" && e == nil {
			reply, e = jobStatus(tx, skey, in.Text)
		}
		if e == nil && in.Command == "/status" && in.Reply != "" {
			var active, waiting int
			e = tx.QueryRow("SELECT count(*) FILTER(WHERE state='running'),count(*) FILTER(WHERE state='queued') FROM inbox WHERE session=? AND job=0 AND seq!=?", skey, a.Seq).Scan(&active, &waiting)
			reply = fmt.Sprintf("%s\n이 대화에서 처리 중 %d건 · 대기 %d건\n%s", in.Reply, active, waiting, reply)
		}
		if e != nil {
			return a, e
		}
		state = "done"
	case "/receipt":
		id, err := strconv.ParseInt(in.Text, 10, 64)
		if err != nil || id < 1 {
			return a, telegram.Denied
		}
		e = tx.QueryRow(`SELECT summary FROM receipts WHERE scope=? AND job=?`, skey, id).Scan(&reply)
		if errors.Is(e, sql.ErrNoRows) {
			reply = "조회 가능한 작업 결과가 없습니다."
		} else if e != nil {
			return a, e
		}
		state = "done"
	case "/model", "/backend", "/default", "/reasoning":
		if e = recordRoute(tx, a.Seq, skey, in); e != nil {
			return a, e
		}
		reply, state = in.Reply, "done"
		if reply == "" {
			return a, telegram.Denied
		}
	case "/skill", "/new": // processed in order on the conversation lane
		if in.Command == "/new" {
			if e = recordRoute(tx, a.Seq, skey, in); e != nil {
				return a, e
			}
		}
	case "/stop":
		if in.Text == "" {
			if _, e = tx.Exec(`UPDATE inbox SET state='closed' WHERE scope=? AND cmd='/tool' AND state='proposed'`, key); e != nil {
				return a, e
			}
			if _, e = tx.Exec(`UPDATE outbox SET state='blocked' WHERE state='pending' AND seq IN (SELECT seq FROM inbox WHERE scope=? AND cmd='/tool' AND state='closed')`, key); e != nil {
				return a, e
			}
			r, e = tx.Exec(`UPDATE inbox SET state='cancelled' WHERE session=? AND job=0 AND seq<? AND state IN ('queued','running')`, skey, a.Seq)
			if e != nil {
				return a, e
			}
			n, _ := r.RowsAffected()
			a.Stop = n > 0
			state = "done"
			reply = "중단할 요청이 없습니다."
			if a.Stop {
				a.StopActive = true
				if _, e = tx.Exec(`DELETE FROM bindings WHERE scope=? AND job=0`, skey); e != nil {
					return a, e
				}
				if _, e = assignOrder(tx, a.Seq); e != nil {
					return a, e
				}
				reply = "중단을 요청했습니다. 이미 실행된 변경을 되돌리지는 않습니다."
			}
		} else {
			a.Job, e = strconv.ParseInt(in.Text, 10, 64)
			if e != nil || a.Job < 1 {
				return a, telegram.Denied
			}
			var hasJob bool
			var runningSeq, runningJob int64
			rows, qe := tx.Query(`SELECT seq,job,state FROM inbox WHERE session=? AND seq<? AND state IN ('queued','running','background') AND (job=? OR (seq=? AND EXISTS(SELECT 1 FROM background b WHERE b.seq=inbox.seq)))`, skey, a.Seq, a.Job, a.Job)
			if qe != nil {
				return a, qe
			}
			for rows.Next() {
				var rSeq, rJob int64
				var rState string
				if e = rows.Scan(&rSeq, &rJob, &rState); e != nil {
					rows.Close()
					return a, e
				}
				if rJob == a.Job {
					hasJob = true
				}
				if rState == "running" {
					runningSeq, runningJob = rSeq, rJob
				}
			}
			if e = rows.Close(); e != nil {
				return a, e
			}
			if e = rows.Err(); e != nil {
				return a, e
			}
			r, e = tx.Exec(`UPDATE inbox SET state='cancelled' WHERE session=? AND seq<? AND state IN ('queued','running','background') AND (job=? OR (seq=? AND EXISTS(SELECT 1 FROM background b WHERE b.seq=inbox.seq)))`, skey, a.Seq, a.Job, a.Job)
			if e != nil {
				return a, e
			}
			n, _ := r.RowsAffected()
			a.Stop = n > 0
			state = "done"
			reply = "중단할 요청이 없습니다."
			if a.Stop {
				if hasJob {
					a.StopActive, a.StopLane = true, a.Job
					if _, e = tx.Exec(`DELETE FROM bindings WHERE scope=? AND job=?`, skey, a.Job); e != nil {
						return a, e
					}
				} else if runningSeq > 0 {
					a.StopActive, a.StopLane, a.StopSeq = true, runningJob, runningSeq
					if _, e = tx.Exec(`DELETE FROM bindings WHERE scope=? AND job=?`, skey, runningJob); e != nil {
						return a, e
					}
				}
				if _, e = assignOrder(tx, a.Seq); e != nil {
					return a, e
				}
				reply = "중단을 요청했습니다. 이미 실행된 변경을 되돌리지는 않습니다."
			}
		}
	default:
		return a, telegram.Denied
	}
	// Keep in-flight files intact if the sender adds a caption or another
	// album item. /now and /stop remain explicit interrupt controls.
	if in.Interrupt && a.Job == 0 && a.Queued && !in.Force {
		var processingFile bool
		e = tx.QueryRow("SELECT EXISTS(SELECT 1 FROM inbox JOIN attachment USING(seq) WHERE session=? AND job=0 AND state='running')", skey).Scan(&processingFile)
		if e != nil {
			return a, e
		}
		if processingFile {
			in.Interrupt = false
		}
	}
	if in.Interrupt && a.Job == 0 && a.Queued {
		a.Stop, e = interruptChat(tx, skey, a.Seq)
		if e != nil {
			return a, e
		}
		if a.Stop {
			a.StopActive = true
		}
	}
	if a.Job == 0 && (in.Force || in.Command == "/now") {
		if _, e = tx.Exec("UPDATE chat_flags SET ready_ms=0 WHERE ready_ms>0 AND seq IN (SELECT seq FROM inbox WHERE session=? AND state='queued' AND job=0)", skey); e != nil {
			return a, e
		}
	}
	// Cancel immediately, but collect a burst of corrections before starting a
	// replacement CLI. No sleep in a worker and no sliding deadline.
	if a.Job == 0 && a.Queued && (a.Stop || in.ReplyID != 0 || in.Wait || in.Force) {
		var ready int64
		if a.Stop && !in.Force && in.FileID == "" {
			a.CollectFor = 650 * time.Millisecond
			ready = time.Now().Add(a.CollectFor).UnixMilli()
		}
		if _, e = tx.Exec("INSERT INTO chat_flags(seq,ready_ms) VALUES(?,?)", a.Seq, ready); e != nil {
			return a, e
		}
	}
	if _, e = tx.Exec(`UPDATE inbox SET job=?,state=? WHERE seq=?`, a.Job, state, a.Seq); e != nil {
		return a, e
	}
	if reply != "" && !in.FromPicker {
		if e = answer(tx, a.Seq, reply); e != nil {
			return a, e
		}
	}
	return a, tx.Commit()
}
func recordRoute(tx *sql.Tx, seq int64, skey string, in telegram.Input) error {
	if in.Backend == "" || in.Model == "" {
		return nil
	}
	if _, e := tx.Exec("INSERT INTO route_changes(seq,scope,backend,model) VALUES(?,?,?,?)", seq, skey, in.Backend, in.Model); e != nil {
		return e
	}
	def := ""
	if in.SaveDefault {
		def = defaultKey(in.Scope)
	}
	if in.Effort != "" || in.Inherit || in.SaveDefault {
		if _, e := tx.Exec("INSERT INTO route_options(seq,effort,inherit,default_for) VALUES(?,?,?,?)", seq, in.Effort, in.Inherit || in.SaveDefault, def); e != nil {
			return e
		}
	}
	return nil
}

func interruptChat(tx *sql.Tx, skey string, seq int64) (bool, error) {
	r, err := tx.Exec(`UPDATE inbox SET state='redirected' WHERE session=? AND job=0 AND cmd='' AND state='running' AND seq<?`, skey, seq)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	if err != nil || n == 0 {
		return false, err
	}
	_, err = tx.Exec(`DELETE FROM bindings WHERE scope=? AND job=0 AND opened=0 AND NOT EXISTS(SELECT 1 FROM codex_threads c WHERE c.native=bindings.native) AND NOT EXISTS(SELECT 1 FROM agy_conversations a WHERE a.native=bindings.native)`, skey)
	return true, err
}

func (s *Store) Claim(policy telegram.Policy) (Turn, error) { return s.ClaimLane(policy, Any) }

type Lane int

const (
	Any Lane = iota
	Chat
	Jobs
)

func (s *Store) ClaimLane(policy telegram.Policy, lane Lane) (Turn, error) {
	return s.ClaimLaneResolved(policy, lane, nil)
}

// resolve uses the gateway's in-memory catalog only, inside this transaction.
func (s *Store) ClaimLaneResolved(policy telegram.Policy, lane Lane, resolve func(string, string) string) (Turn, error) {
	if lane < Any || lane > Jobs {
		return Turn{}, telegram.Denied
	}
	var t Turn
	var k, cmd string
	tx, e := s.db.Begin()
	if e != nil {
		return t, e
	}
	defer tx.Rollback()
	now := time.Now().UnixMilli()
	e = tx.QueryRow(`SELECT seq,scope,job,body,cmd,src FROM inbox q WHERE state='queued' AND (?=0 OR (?=1 AND job=0) OR (?=2 AND job>0))
 AND NOT EXISTS(SELECT 1 FROM inbox r WHERE r.session=q.session AND r.job=q.job AND r.state='running')
 AND (q.job!=0 OR NOT EXISTS(SELECT 1 FROM inbox w JOIN chat_flags f USING(seq) WHERE w.state='queued' AND w.session=q.session AND w.job=0 AND w.seq<=q.seq AND f.ready_ms>? AND f.ready_ms<=?))
 ORDER BY seq LIMIT 1`, lane, lane, lane, now, now+1000).Scan(&t.Seq, &k, &t.Job, &t.Text, &cmd, &t.Source)
	if e != nil {
		return t, e
	}
	if e = json.Unmarshal([]byte(k), &t.Scope); e != nil || t.Scope.Key() != k {
		return t, telegram.Denied
	}
	sk := t.Scope.SessionKey()
	t.Command = cmd
	if !policy.Allows(t.Scope, cmd != "" || t.Job > 0) {
		if _, e = tx.Exec(`UPDATE inbox SET state='blocked' WHERE seq=?`, t.Seq); e != nil {
			return t, e
		}
		return Turn{}, tx.Commit()
	}
	if cmd == "/approve" {
		if _, e = tx.Exec(`UPDATE inbox SET state='running' WHERE seq=?`, t.Seq); e != nil {
			return t, e
		}
		if t.Ord, e = assignOrder(tx, t.Seq); e != nil {
			return t, e
		}
		return t, tx.Commit()
	}
	if cmd == "/new" {
		if _, e = tx.Exec(`DELETE FROM bindings WHERE scope=? AND job=0`, sk); e != nil {
			return t, e
		}
		if _, e = tx.Exec(`UPDATE inbox SET state='done' WHERE seq=?`, t.Seq); e != nil {
			return t, e
		}
		if _, e = assignOrder(tx, t.Seq); e != nil {
			return t, e
		}
		msg := "일반 대화를 새로 시작합니다. 기존 작업은 유지됩니다."
		var resetRoute bool
		if e = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM route_changes WHERE seq=?)`, t.Seq).Scan(&resetRoute); e != nil {
			return t, e
		}
		if resetRoute {
			msg = "일반 대화를 새로 시작하고 모델 설정도 기본값으로 되돌렸습니다. 기존 작업은 유지됩니다."
		}
		if e = answer(tx, t.Seq, msg); e != nil {
			return t, e
		}
		return t, tx.Commit()
	}
	if e = tx.QueryRow("SELECT file_id,kind FROM attachment WHERE seq=?", t.Seq).Scan(&t.FileID, &t.FileType); e != nil && e != sql.ErrNoRows {
		return t, e
	}
	anchor := t.Seq
	if t.Job > 0 || cmd == "/job" {
		// A background follow-up inherits the initiating turn's route, even
		// when the user changes providers while the command is running.
		if e = tx.QueryRow(`SELECT coalesce((SELECT anchor FROM background WHERE seq=?),?),
            EXISTS(SELECT 1 FROM background WHERE seq=? AND closed IS NOT NULL),
            EXISTS(SELECT 1 FROM background b LEFT JOIN background_policy p USING(seq) WHERE b.seq=? AND b.result<>0 AND b.closed IS NOT NULL AND NOT (coalesce(p.mode,'')='until' AND b.result=75))`,
			t.Seq, t.Job, t.Seq, t.Seq).Scan(&anchor, &t.Followup, &t.Recovery); e != nil {
			return t, e
		}
		if anchor == 0 {
			anchor = t.Seq
		}
	}
	v, err := selection(tx, t.Scope, anchor, false)
	if err != nil {
		return t, err
	}
	t.Backend, t.Model, t.Effort = v.Backend, v.Model, v.Effort
	if resolve != nil && v.Backend == "claude" && !strings.HasPrefix(v.Model, "claude-") {
		// A background completion uses its initiating request as anchor.
		err = tx.QueryRow("SELECT model FROM resolved_models WHERE seq=?", anchor).Scan(&t.Model)
		if err == sql.ErrNoRows {
			t.Model = resolve(v.Backend, v.Model)
			_, err = tx.Exec("INSERT INTO resolved_models(seq,model) VALUES(?,?)", anchor, t.Model)
		}
		if err != nil {
			return Turn{}, err
		}
	}
	if cmd == "" && t.Job == 0 && t.FileID == "" {
		// Messages typed while the previous answer was running become one turn, in order.
		// Stop before another sender's message so permissions, notes, learning and reply targets stay intact.
		rows, qe := tx.Query(`SELECT seq,scope,CASE WHEN EXISTS(SELECT 1 FROM attachment WHERE seq=inbox.seq) THEN 'media' ELSE cmd END,body FROM inbox WHERE session=? AND job=0 AND state='queued' AND seq>? AND seq<coalesce((SELECT min(seq) FROM route_changes LEFT JOIN route_options USING(seq) WHERE (scope=? OR default_for=?) AND seq>?),9223372036854775807) ORDER BY seq LIMIT 9`, sk, t.Seq, sk, defaultKey(t.Scope), t.Seq)
		if qe != nil {
			return t, qe
		}
		var more []int64
		var included []int64
		for rows.Next() {
			var seq int64
			var mScope, c, b string
			if e = rows.Scan(&seq, &mScope, &c, &b); e != nil {
				rows.Close()
				return t, e
			}
			if mScope != k || c != "" || len(more) >= 8 || len(t.Text)+len(b) > 12000 {
				break
			}
			more = append(more, seq)
			// A repeated mention while queued requests one answer.
			if t.Scope.Access != "research-owner" || b != t.Text {
				t.Text += "\n\n" + b
				included = append(included, seq)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return t, err
		}
		for _, seq := range included {
			if _, e = tx.Exec("INSERT INTO chat_merges(parent,seq) VALUES(?,?)", t.Seq, seq); e != nil {
				return t, e
			}
		}
		for _, seq := range more {
			if _, e = tx.Exec(`UPDATE inbox SET state='merged' WHERE seq=?`, seq); e != nil {
				return t, e
			}
		}
		t.Merged = more
	}
	if t.Job > 0 && cmd != "/job" {
		// A follow-up must never turn into a new execution after a failure,
		// cancellation, crash, or revocation removed its previous generation.
		var ready bool
		e = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM bindings WHERE scope=? AND job=? AND opened=1)`, sk, t.Job).Scan(&ready)
		if e != nil {
			return Turn{}, e
		}
		if !ready {
			if _, e = tx.Exec(`UPDATE inbox SET state='rejected' WHERE seq=?`, t.Seq); e != nil {
				return Turn{}, e
			}
			if e = answer(tx, t.Seq, cannotResume); e != nil {
				return Turn{}, e
			}
			return Turn{}, tx.Commit()
		}
	} else if _, e = tx.Exec(`INSERT INTO bindings(scope,job,native) VALUES(?,?,?) ON CONFLICT(scope,job) DO NOTHING`, sk, t.Job, uuid.NewString()); e != nil {
		return t, e
	}
	if e = tx.QueryRow(`SELECT native,opened FROM bindings WHERE scope=? AND job=?`, sk, t.Job).Scan(&t.Native, &t.Resume); e != nil {
		return t, e
	}
	if _, e = tx.Exec(`UPDATE inbox SET state='running' WHERE seq=?`, t.Seq); e != nil {
		return t, e
	}
	if t.Ord, e = assignOrder(tx, t.Seq); e != nil {
		return t, e
	}
	return t, tx.Commit()
}
func (s *Store) Finish(t Turn, text string, stats json.RawMessage, ok bool) error {
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	key := t.Scope.Key()
	sk := t.Scope.SessionKey()
	state := "done"
	if !ok {
		state = "unknown"
		reason := t.Failure
		if reason == "" {
			reason = "실행기에서 최종 응답을 받지 못했습니다."
		}
		text = fmt.Sprintf("요청 #%d · %s 이미 실행된 작업이 있을 수 있어 반복하지 않았습니다. 다음 메시지에서 직전 대화를 참고할 수 있습니다.", t.Seq, reason)
	}
	r, e := tx.Exec(`UPDATE inbox SET state=? WHERE seq=? AND scope=? AND job=? AND state='running' AND EXISTS(SELECT 1 FROM bindings WHERE scope=? AND job=? AND native=?)`, state, t.Seq, key, t.Job, sk, t.Job, t.Native)
	if e != nil {
		return e
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Stale
	}
	if e = learn(tx, t, text, ok); e != nil {
		return e
	}
	if ok {
		for _, seq := range t.backgroundRead {
			if _, e = tx.Exec("INSERT OR IGNORE INTO background_seen(native,backend,session,seq) VALUES(?,?,?,?)", t.Native, t.HistoryBackend(), t.SessionID(), seq); e != nil {
				return e
			}
		}
		if t.Export != "" {
			if _, e = tx.Exec("INSERT INTO outgoing(seq,folder) VALUES(?,?)", t.Seq, t.Export); e != nil {
				return e
			}
		}
		if t.ModelLabel != "" {
			if _, e = tx.Exec("INSERT INTO answer_models(seq,label) VALUES(?,?)", t.Seq, t.ModelLabel); e != nil {
				return e
			}
		}
		if t.Backend != "" {
			if _, e = tx.Exec("INSERT INTO confirmed_turns(seq,native,backend) VALUES(?,?,?)", t.Seq, t.Native, t.HistoryBackend()); e != nil {
				return e
			}
		}
		if t.Bridge != "" && t.Backend != "codex" && t.Backend != "agy" {
			if e = saveSegment(tx, t, t.Session); e != nil {
				return e
			}
		}
		if e = recordWindow(tx, t, stats); e != nil {
			return e
		}
		if e = saveSupplied(tx, t); e != nil {
			return e
		}
		_, e = tx.Exec(`UPDATE bindings SET opened=1 WHERE native=?`, t.Native)
	} else {
		_, e = tx.Exec(`DELETE FROM bindings WHERE native=?`, t.Native)
	}
	if e != nil {
		return e
	}
	displayJob := t.Job
	if t.Followup {
		displayJob = t.Seq
	}
	if displayJob > 0 {
		prefix := fmt.Sprintf("#%d %s · ", displayJob, state)
		line, _, _ := strings.Cut(text, "\n")
		brief := []rune(prefix + line)
		if len(brief) > 800 {
			brief = append(brief[:799], '…')
		}
		if _, e = tx.Exec(`INSERT OR REPLACE INTO receipts VALUES(?,?,?)`, sk, displayJob, string(brief)); e != nil {
			return e
		}
		text = prefix + text
	}
	if len(stats) > 0 && json.Valid(stats) {
		if _, e = tx.Exec(`INSERT INTO usage VALUES(?,?)`, t.Seq, string(stats)); e != nil {
			return e
		}
	}
	if e = answer(tx, t.Seq, text); e != nil {
		return e
	}
	return tx.Commit()
}
