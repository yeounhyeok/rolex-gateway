package gateway

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"testing"
)

func TestOwnerToolApproval(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db")
	scratch := filepath.Join(dir, "notes")
	must(t, os.Mkdir(scratch, 0700))
	p := policy()
	p.Chats[42] = telegram.Rule{Private: true, Profile: "owner", Workspace: "home", Access: "a", Users: map[int64]bool{42: true}, Admins: map[int64]bool{42: true}}
	owner, e := p.Admit(privateUpdate(1, "test"))
	must(t, e)
	start := func() *Engine {
		db := fresh(t, path)
		g := New(db, func() telegram.Policy { return p }, nil)
		must(t, g.AttachLocal(owner.Scope, scratch))
		return g
	}
	g := start()
	ctx := context.Background()
	confirm := func(id, reply int64, cmd string) telegram.Update {
		u := privateUpdate(id, cmd)
		u.Message.Reply = &telegram.Message{ID: reply, From: telegram.User{ID: 11, Bot: true}, Chat: u.Message.Chat}
		return u
	}
	for _, u := range []telegram.Update{update(1, "/tool arch"), privateUpdate(1, "/approve"), privateUpdate(1, "/tool arch; echo bad"), confirm(1, 40, "/approve note bad")} {
		if _, e := g.Ingest(u); !errors.Is(e, telegram.Denied) {
			t.Fatal("allowed unsafe operation")
		}
	}
	input(t, g, privateUpdate(2, "/tool note 안녕하세요"))
	deliver(t, g, 40)
	if !errors.Is(g.Work(ctx), sql.ErrNoRows) {
		t.Fatal("premature work")
	}
	input(t, g, confirm(3, 41, "/approve"))
	deliver(t, g, 42)
	a := input(t, g, confirm(4, 40, "/approve"))
	must(t, g.Work(ctx))
	d := deliver(t, g, 43)
	name := fmt.Sprintf("note-%d.txt", a.Seq)
	data, e := os.ReadFile(filepath.Join(scratch, name))
	must(t, e)
	if string(data) != "안녕하세요" || !strings.Contains(d.Body, name) {
		t.Fatal("write")
	}
	input(t, g, confirm(5, 40, "/approve"))
	deliver(t, g, 44)
	if !errors.Is(g.Work(ctx), sql.ErrNoRows) {
		t.Fatal("replay")
	}
	input(t, g, privateUpdate(6, "/tool arch"))
	deliver(t, g, 45)
	input(t, g, confirm(7, 45, "/approve"))
	must(t, g.Work(ctx))
	if !strings.HasPrefix(deliver(t, g, 46).Body, "서버 아키텍처: ") {
		t.Fatal("arch")
	}
	input(t, g, privateUpdate(8, "/tool note no"))
	deliver(t, g, 47)
	input(t, g, confirm(9, 47, "/deny"))
	deliver(t, g, 48)
	input(t, g, confirm(10, 47, "/approve"))
	deliver(t, g, 49)
	if !errors.Is(g.Work(ctx), sql.ErrNoRows) {
		t.Fatal("denial replay")
	}
	input(t, g, privateUpdate(11, "/tool note no"))
	deliver(t, g, 50)
	g.Close()
	g.db.Close()
	g = start()
	defer g.Close()
	input(t, g, confirm(12, 50, "/approve"))
	deliver(t, g, 51)
	if !errors.Is(g.Work(ctx), sql.ErrNoRows) {
		t.Fatal("restart replay")
	}
	input(t, g, privateUpdate(13, "/tool note no"))
	deliver(t, g, 52)
	input(t, g, confirm(14, 52, "/approve"))
	delete(p.Chats[42].Admins, 42)
	must(t, g.Work(ctx))
	list, e := os.ReadDir(scratch)
	must(t, e)
	if len(list) != 1 {
		t.Fatal("revoked")
	}
}
func TestLocalDoesNotOverwrite(t *testing.T) {
	dir := t.TempDir()
	root, e := os.OpenRoot(dir)
	must(t, e)
	defer root.Close()
	link := filepath.Join(dir, "note-1.txt")
	target := filepath.Join(t.TempDir(), "other")
	must(t, os.WriteFile(target, []byte("protected"), 0600))
	must(t, os.Symlink(target, link))
	l := LocalTools{root: root}
	if _, ok := l.note(store.Turn{Seq: 1, Text: "note unwanted"}); ok {
		t.Fatal("symlink")
	}
	b, e := os.ReadFile(target)
	must(t, e)
	if string(b) != "protected" {
		t.Fatal("overwrite")
	}
}
