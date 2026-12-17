package store

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"rolex/internal/continuity"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// Optional local benchmark. Read only the selected research topic, suppress all
// message text, never call a provider or modify the production database.
func TestReplayTopic(t *testing.T) {
	seq, err := strconv.ParseInt(os.Getenv("ROLEX_REPLAY_SEQ"), 10, 64)
	if err != nil || seq < 1 {
		t.SkipNow()
	}
	home, _ := os.UserHomeDir()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(home, ".rolex/rolex.db")+"?mode=ro&_pragma=query_only(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	s := Store{db: db}
	turn := Turn{Seq: seq}
	var scope string
	if err = db.QueryRow("SELECT scope,src,body FROM inbox WHERE seq=? AND cmd='' AND state='done'", seq).Scan(&scope, &turn.Source, &turn.Text); err != nil {
		t.Fatal(err)
	}
	if json.Unmarshal([]byte(scope), &turn.Scope) != nil || turn.Scope.Access != "research-owner" {
		t.Fatal("expected research turn")
	}
	q := strings.ReplaceAll(turn.Text, "@"+turn.Scope.Bot, "")
	room, err := s.TopicContext(&turn, continuity.Terms(q), TopicRecall(q))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("cold replay, messages=%d chars=%d", len(turn.Supplied), utf8.RuneCountInString(room))
}
