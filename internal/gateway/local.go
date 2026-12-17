package gateway

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"
)

// AttachLocal is startup-only and opt-in. The pinned private root must be an
// empty, dedicated scratch workspace, never a profile or a project directory.
type LocalTools struct {
	owner telegram.Scope
	root  *os.Root
}

func (g *Engine) AttachLocal(owner telegram.Scope, dir string) error {
	if g.local != nil || owner.Kind != "dm" || !g.policy().Allows(owner, true) || !filepath.IsAbs(dir) {
		return telegram.Denied
	}
	resolved, e := filepath.EvalSymlinks(dir)
	if e != nil || resolved != dir {
		return telegram.Denied
	}
	root, e := os.OpenRoot(dir)
	if e != nil {
		return e
	}
	st, e := root.Stat(".")
	if e != nil || st.Mode().Perm() != 0700 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		root.Close()
		return telegram.Denied
	}
	g.local = &LocalTools{owner, root}
	return nil
}
func (g *Engine) localAllows(s telegram.Scope) bool {
	return g.local != nil && s == g.local.owner && g.policy().Allows(s, true) && (g.admit == nil || g.admit(s))
}
func localOp(text string) bool {
	if text == "arch" {
		return true
	}
	if strings.HasPrefix(text, "read ") || strings.HasPrefix(text, "revise ") {
		_, _, ok := noteRef(text)
		return ok
	}
	v, ok := strings.CutPrefix(text, "note ")
	return ok && strings.TrimSpace(v) != "" && utf8.ValidString(v) && len(v) <= 1024 && strings.IndexFunc(v, func(r rune) bool { return !unicode.IsPrint(r) }) < 0
}
func (g *Engine) runLocal(ctx context.Context, t store.Turn) error {
	if !g.localAllows(t.Scope) || !localOp(t.Text) || !g.db.LocalReady(t) || ctx.Err() != nil {
		return g.db.FinishLocal(t, "")
	}
	reply := "실행 결과를 확인하지 못했습니다. 자동으로 재시도하지 않습니다."
	var digest []byte
	var parent int64
	if t.Text == "arch" {
		sub, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(sub, "/usr/bin/uname", "-m")
		cmd.Dir = "/"
		cmd.Env = []string{"LANG=C"}
		if out, e := cmd.Output(); e == nil {
			reply = "서버 아키텍처: " + strings.TrimSpace(string(out))
		}
	} else {
		data, create := strings.CutPrefix(t.Text, "note ")
		if !create {
			id, replacement, _ := noteRef(t.Text)
			old, ok := g.readVersion(t, id)
			if !ok {
				reply = "등록된 원본을 확인할 수 없습니다. 파일을 만들지 않았습니다."
			} else if replacement == "" {
				reply = fmt.Sprintf("메모 #%d │ %s", id, old)
			} else {
				create = true
				data = replacement
				parent = id
			}
		}
		if create && ctx.Err() == nil && g.localAllows(t.Scope) && g.db.LocalReady(t) {
			op := t
			op.Text = "note " + data
			if name, ok := g.local.note(op); ok {
				h := sha256.Sum256([]byte(data))
				digest = h[:]
				reply = "전용 작업 공간에 저장했습니다: " + name
				if parent > 0 {
					reply += fmt.Sprintf(" (원본 #%d 보존)", parent)
				}
			}
		}
	}
	if !g.localAllows(t.Scope) || ctx.Err() != nil {
		reply = ""
	}
	e := g.db.FinishNote(t, reply, digest, parent)
	if errors.Is(e, store.Stale) && ctx.Err() != nil {
		return nil
	}
	return e
}
func (l *LocalTools) note(t store.Turn) (string, bool) {
	name := fmt.Sprintf("note-%d.txt", t.Seq)
	data := strings.TrimPrefix(t.Text, "note ")
	f, e := l.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return "", false
	}
	defer f.Close()
	if n, e := f.WriteString(data); e != nil || n != len(data) || f.Sync() != nil {
		return "", false
	}
	b := make([]byte, len(data))
	n, e := f.ReadAt(b, 0)
	return name, e == nil && n == len(data) && string(b) == data
}
