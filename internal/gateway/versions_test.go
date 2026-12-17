package gateway

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestApprovedVersions(t *testing.T) {
	dir := t.TempDir()
	scratch := filepath.Join(dir, "notes")
	must(t, os.Mkdir(scratch, 0700))
	path := filepath.Join(dir, "db")
	p := policy()
	p.Chats[42] = telegram.Rule{Private: true, Profile: "owner", Workspace: "home", Access: "a", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}}
	owner, e := p.Admit(privateUpdate(1, "check"))
	must(t, e)
	start := func() *Engine {
		g := New(fresh(t, path), func() telegram.Policy { return p }, nil)
		must(t, g.AttachLocal(owner.Scope, scratch))
		return g
	}
	g := start()
	ctx := context.Background()
	for _, bad := range []string{"read ../1", "read 01", "read 2 extra", "revise 3", "revise -3 x", "revise 2 x\ny"} {
		if _, e := g.Ingest(privateUpdate(1, "/tool "+bad)); e != telegram.Denied {
			t.Fatal("accepted invalid op")
		}
	}
	var id int64 = 10
	request := func(op string) int64 {
		id += 4
		input(t, g, privateUpdate(id, "/tool "+op))
		deliver(t, g, id+500)
		u := privateUpdate(id+1, "/approve")
		u.Message.Reply = &telegram.Message{ID: id + 500, From: telegram.User{ID: 11, Bot: true}, Chat: u.Message.Chat}
		a := input(t, g, u)
		if !input(t, g, u).Duplicate {
			t.Fatal("approval replay")
		}
		return a.Seq
	}
	finish := func() string { must(t, g.Work(ctx)); return deliver(t, g, id+501).Body }
	n := request("note 원본")
	if !strings.Contains(finish(), "note-") {
		t.Fatal("creation")
	}
	file := func(n int64) string { return filepath.Join(scratch, fmt.Sprintf("note-%d.txt", n)) }
	read := fmt.Sprintf("read %d", n)
	rev := fmt.Sprintf("revise %d 수정본", n)
	g.Close()
	g.db.Close()
	g = start()
	defer g.Close()
	request(read)
	if !strings.Contains(finish(), "원본") {
		t.Fatal("read after restart")
	}
	second := request(rev)
	if !strings.Contains(finish(), "보존") {
		t.Fatal("revision")
	}
	for i, want := range map[int64]string{n: "원본", second: "수정본"} {
		v, e := os.ReadFile(file(i))
		must(t, e)
		if string(v) != want {
			t.Fatal("version mismatch")
		}
	}
	request(fmt.Sprintf("read %d", second))
	if !strings.Contains(finish(), "수정본") {
		t.Fatal("revision read")
	}
	deny := func() {
		if s := finish(); !strings.Contains(s, "확인할 수 없") || strings.Contains(s, "원본발췌") {
			t.Fatal("unchecked read")
		}
	}
	request(rev)
	must(t, os.WriteFile(file(n), []byte("원본발췌"), 0600))
	deny()
	must(t, os.WriteFile(file(n), []byte("원본"), 0600))
	outside := filepath.Join(dir, "outside")
	must(t, os.Link(file(n), outside))
	request(read)
	deny()
	must(t, os.Remove(file(n)))
	must(t, os.Symlink(outside, file(n)))
	request(read)
	deny()
	request(fmt.Sprintf("revise %d 변경", second))
	delete(p.Chats[42].Admins, 42)
	must(t, g.Work(ctx))
	files, e := os.ReadDir(scratch)
	must(t, e)
	if len(files) != 2 {
		t.Fatal("unapproved side effect")
	}
}
