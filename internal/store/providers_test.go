package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestUpgradeProviderRoutes(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "rolex.db"))
	if err != nil {
		t.Fatal(err)
	}
	scope := telegram.Scope{Kind: "dm", Chat: 42, Sender: 42, Bot: "fake"}
	_, err = db.Exec(strings.Replace(schema, ",'anthropic-api','agy'", "", 1))
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,cmd,body,src,state) VALUES(1,'bot',1,?,'/model','test',10,'done');
 INSERT INTO route_changes(seq,scope,backend,model) VALUES(1,?,'codex','gpt-a')`, scope.Key(), scope.Key())
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if b, m, e := s.Route(scope, ""); e != nil || b != "codex" || m != "gpt-a" {
		t.Fatal(b, m, e)
	}
	if _, e := s.Accept(telegram.Input{UpdateID: 2, MessageID: 11, Scope: scope, Command: "/backend", Reply: "ok", Backend: "anthropic-api", Model: "claude-sonnet-5-5"}); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, err = Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if b, m, e := s.Route(scope, ""); e != nil || b != "anthropic-api" || m != "claude-sonnet-5-5" {
		t.Fatal(b, m, e)
	}
	if b, m, e := s.Route(scope, "codex"); e != nil || b != "codex" || m != "gpt-a" {
		t.Fatal(b, m, e)
	}
}

// The production database already has anthropic-api but not agy.
func TestUpgradeAgyRouteAndConversation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "db")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "rolex.db"))
	if err != nil {
		t.Fatal(err)
	}
	scope := telegram.Scope{Kind: "dm", Chat: 42, Sender: 42, Bot: "fake"}
	old := strings.Replace(schema, ",'agy'", "", 1)
	if old == schema {
		t.Fatal("schema has no agy backend")
	}
	if _, err = db.Exec(old); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(`INSERT INTO inbox(seq,bot,uid,scope,cmd,body,src,state) VALUES(1,'bot',1,?,'/model','test',10,'done');
 INSERT INTO route_changes(seq,scope,backend,model) VALUES(1,?,'anthropic-api','claude-sonnet-5-5')`, scope.Key(), scope.Key()); err != nil {
		t.Fatal(err)
	}
	db.Close()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if b, m, e := s.Route(scope, ""); e != nil || b != "anthropic-api" || m != "claude-sonnet-5-5" {
		t.Fatal(b, m, e)
	}
	if _, e := s.Accept(telegram.Input{UpdateID: 2, MessageID: 11, Scope: scope, Command: "/backend", Reply: "ok", Backend: "agy", Model: "gemini-4-neon-high"}); e != nil {
		t.Fatal(e)
	}
	if b, m, e := s.Route(scope, ""); e != nil || b != "agy" || m != "gemini-4-neon-high" {
		t.Fatal(b, m, e)
	}
	if b, m, e := s.Route(scope, "anthropic-api"); e != nil || b != "anthropic-api" || m != "claude-sonnet-5-5" {
		t.Fatal(b, m, e)
	}
}
