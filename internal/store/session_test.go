package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func researchPolicy() (telegram.Scope, telegram.Scope, telegram.Policy) {
	owner := telegram.Scope{
		Bot: "test_bot", Kind: "topic", Chat: -11, Sender: 42, Thread: 7,
		Profile: "research-library-617", Workspace: "research", Access: "research-owner",
	}
	member := owner
	member.Sender = 44
	p := telegram.Policy{
		Bot: "test_bot", BotID: 11,
		Chats: map[int64]telegram.Rule{
			-11: {
				Profile: "research-library-617", Workspace: "research", Access: "research-owner",
				Users: map[int64]bool{42: true, 44: true}, Admins: map[int64]bool{42: true},
				PeerBots: map[int64]bool{45: true},
			},
		},
	}
	return owner, member, p
}

func TestMigrateSharedResearchSession(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	ensure(t, os.Mkdir(dir, 0700))
	raw, err := sql.Open("sqlite", filepath.Join(dir, "rolex.db"))
	ensure(t, err)

	// Build a pre-migration schema without inbox.session and with serial on (scope,job).
	oldSchema := strings.Replace(schema, "\n  session TEXT NOT NULL DEFAULT '',", "", 1)
	oldSchema = strings.Replace(oldSchema, "CREATE INDEX IF NOT EXISTS inbox_session ON inbox(session,seq);\n", "", 1)
	oldSchema = strings.Replace(oldSchema, "ON inbox(session,job)", "ON inbox(scope,job)", 1)
	_, err = raw.Exec(oldSchema)
	ensure(t, err)

	owner, member, _ := researchPolicy()
	bot := owner
	bot.Sender = 45
	bot.Enrolled = true
	dm := telegram.Scope{Bot: "test_bot", Kind: "dm", Chat: 42, Sender: 42, Access: "owner"}
	forum := telegram.Scope{Bot: "test_bot", Kind: "topic", Chat: -10, Sender: 42, Thread: 7, Access: "forum-owner"}
	shared := owner.SessionKey()
	if bot.SessionKey() != shared || member.SessionKey() != shared {
		t.Fatalf("session keys diverged: owner=%s member=%s bot=%s", shared, member.SessionKey(), bot.SessionKey())
	}

	_, err = raw.Exec(`INSERT INTO inbox(seq,bot,uid,scope,job,cmd,body,src,state) VALUES
		(1,'test_bot',1,?,0,'','owner msg',101,'done'),
		(2,'test_bot',2,?,0,'/model','gpt-a',102,'done'),
		(3,'test_bot',3,?,5,'/job','job five',103,'done'),
		(4,'test_bot',4,?,0,'','dm msg',104,'done'),
		(5,'test_bot',5,?,0,'','forum msg',105,'done')`,
		owner.Key(), member.Key(), member.Key(), dm.Key(), forum.Key())
	ensure(t, err)
	_, err = raw.Exec(`INSERT INTO route_changes(seq,scope,backend,model) VALUES
		(1,?,'claude','sonnet'),
		(2,?,'codex','gpt-a'),
		(4,?,'claude','opus'),
		(5,?,'claude','haiku')`,
		owner.Key(), member.Key(), dm.Key(), forum.Key())
	ensure(t, err)
	_, err = raw.Exec(`INSERT INTO bindings(scope,job,native,opened) VALUES
		(?,0,'legacy-owner-native',1),
		(?,5,'legacy-job-5-native',1)`,
		owner.Key(), member.Key())
	ensure(t, err)
	_, err = raw.Exec(`INSERT INTO confirmed_turns(seq,native,backend) VALUES(1,'legacy-owner-native','claude')`)
	ensure(t, err)
	_, err = raw.Exec(`INSERT INTO receipts(scope,job,summary) VALUES(?,5,'job 5 summary')`, member.Key())
	ensure(t, err)
	ensure(t, raw.Close())

	db, err := Open(dir)
	ensure(t, err)
	defer db.Close()

	// inbox.session backfilled correctly; DM/forum stay isolated.
	var s1, s2, s3, s4, s5 string
	ensure(t, db.db.QueryRow("SELECT session FROM inbox WHERE seq=1").Scan(&s1))
	ensure(t, db.db.QueryRow("SELECT session FROM inbox WHERE seq=2").Scan(&s2))
	ensure(t, db.db.QueryRow("SELECT session FROM inbox WHERE seq=3").Scan(&s3))
	ensure(t, db.db.QueryRow("SELECT session FROM inbox WHERE seq=4").Scan(&s4))
	ensure(t, db.db.QueryRow("SELECT session FROM inbox WHERE seq=5").Scan(&s5))
	if s1 != shared || s2 != shared || s3 != shared {
		t.Fatalf("research topic rows not normalized: %q %q %q want %q", s1, s2, s3, shared)
	}
	if s4 != dm.Key() || s5 != forum.Key() {
		t.Fatalf("non-research rows unexpectedly normalized: dm=%q forum=%q", s4, s5)
	}

	// serial index moved to (session,job).
	var serialSQL string
	ensure(t, db.db.QueryRow("SELECT sql FROM sqlite_master WHERE type='index' AND name='serial'").Scan(&serialSQL))
	if !strings.Contains(serialSQL, "(session,job)") {
		t.Fatalf("serial index not updated: %s", serialSQL)
	}

	// Latest route_change (member seq=2) wins for owner too; DM/forum isolated.
	b, m, err := db.Route(owner, "")
	ensure(t, err)
	if b != "codex" || m != "gpt-a" {
		t.Fatalf("owner did not see migrated shared route: %s/%s", b, m)
	}
	if b, m, err = db.Route(dm, ""); err != nil || b != "claude" || m != "opus" {
		t.Fatalf("dm route broken: %s/%s %v", b, m, err)
	}
	if b, m, err = db.Route(forum, ""); err != nil || b != "claude" || m != "haiku" {
		t.Fatalf("forum route broken: %s/%s %v", b, m, err)
	}

	// job=0 legacy binding preserved intact (FK safety); job=5 binding & receipt normalized.
	var legacyOwnerCount, sharedJobCount, receiptCount int
	ensure(t, db.db.QueryRow("SELECT count(*) FROM bindings WHERE scope=? AND job=0 AND native='legacy-owner-native'", owner.Key()).Scan(&legacyOwnerCount))
	ensure(t, db.db.QueryRow("SELECT count(*) FROM bindings WHERE scope=? AND job=5 AND native='legacy-job-5-native'", shared).Scan(&sharedJobCount))
	ensure(t, db.db.QueryRow("SELECT count(*) FROM receipts WHERE scope=? AND job=5", shared).Scan(&receiptCount))
	if legacyOwnerCount != 1 || sharedJobCount != 1 || receiptCount != 1 {
		t.Fatalf("binding/receipt migration mismatch: legacy0=%d job5=%d receipt=%d", legacyOwnerCount, sharedJobCount, receiptCount)
	}
}

func TestSharedResearchTopicSerialization(t *testing.T) {
	db, err := Open(t.TempDir() + "/db")
	ensure(t, err)
	defer db.Close()

	owner, member, p := researchPolicy()

	// 1. Owner starts a turn; member's turn must NOT run concurrently in the same topic.
	_, err = db.Accept(telegram.Input{Scope: owner, Text: "owner first", UpdateID: 1, MessageID: 1})
	ensure(t, err)
	t1, err := db.Claim(p)
	ensure(t, err)
	if t1.Scope.Sender != owner.Sender {
		t.Fatalf("unexpected sender: %+v", t1.Scope)
	}

	_, err = db.Accept(telegram.Input{Scope: member, Text: "member second", UpdateID: 2, MessageID: 2})
	ensure(t, err)
	if _, err = db.Claim(p); err != sql.ErrNoRows {
		t.Fatalf("member ran concurrently with owner in shared topic: %v", err)
	}

	// 2. Finish owner turn, drain member's queued turn so it shares the session,
	//    then queue owner + member back-to-back: different senders must NOT be
	//    merged into one turn; order is preserved.
	t1.Backend = "claude"
	ensure(t, db.Finish(t1, "owner reply", nil, true))
	d, err := db.TakeDelivery()
	ensure(t, err)
	ensure(t, db.CompleteDelivery(d, 201, false))

	tMember, err := db.Claim(p)
	ensure(t, err)
	if tMember.Text != "member second" || tMember.Scope.Sender != member.Sender {
		t.Fatalf("expected member second, got %q sender=%d", tMember.Text, tMember.Scope.Sender)
	}
	if tMember.Native != t1.Native {
		t.Fatalf("member second did not reuse shared topic native session: %q vs %q", tMember.Native, t1.Native)
	}
	tMember.Backend = "claude"
	ensure(t, db.Finish(tMember, "member reply", nil, true))
	d, err = db.TakeDelivery()
	ensure(t, err)
	ensure(t, db.CompleteDelivery(d, 202, false))

	_, err = db.Accept(telegram.Input{Scope: owner, Text: "owner next", UpdateID: 3, MessageID: 3})
	ensure(t, err)
	_, err = db.Accept(telegram.Input{Scope: member, Text: "member next", UpdateID: 4, MessageID: 4})
	ensure(t, err)
	t2, err := db.Claim(p)
	ensure(t, err)
	if t2.Text != "owner next" || t2.Scope.Sender != owner.Sender {
		t.Fatalf("expected owner turn unmerged, got %q sender=%d", t2.Text, t2.Scope.Sender)
	}
	if t2.Native != t1.Native {
		t.Fatalf("owner turn lost session: %q vs %q", t2.Native, t1.Native)
	}
	t2.Backend = "claude"
	ensure(t, db.Finish(t2, "ok", nil, true))

	t3, err := db.Claim(p)
	ensure(t, err)
	if t3.Text != "member next" || t3.Scope.Sender != member.Sender {
		t.Fatalf("expected member turn unmerged, got %q sender=%d", t3.Text, t3.Scope.Sender)
	}
	if t3.Native != t1.Native {
		t.Fatalf("member did not reuse shared topic native session: %q vs %q", t3.Native, t1.Native)
	}

	// 3. /stop from owner targets member's running turn in the shared topic.
	act, err := db.Accept(telegram.Input{Scope: owner, Command: "/stop", UpdateID: 5, MessageID: 5})
	ensure(t, err)
	if !act.Stop {
		t.Fatalf("owner /stop did not target member's running turn in shared topic: %+v", act)
	}

	// 4. /new from member resets the shared topic session.
	_, err = db.Accept(telegram.Input{Scope: member, Command: "/new", UpdateID: 6, MessageID: 6})
	ensure(t, err)
	if _, err = db.Claim(p); err != nil {
		// /new is claimed internally or immediately rotates binding on next turn; ignore ErrNoRows.
		if err != sql.ErrNoRows {
			t.Fatal(err)
		}
	}
	_, err = db.Accept(telegram.Input{Scope: owner, Text: "after new", UpdateID: 7, MessageID: 7})
	ensure(t, err)
	t4, err := db.Claim(p)
	ensure(t, err)
	if t4.Native == t1.Native {
		t.Fatalf("/new from member did not rotate shared topic native session: %q", t4.Native)
	}
}
