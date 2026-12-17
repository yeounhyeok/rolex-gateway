package gateway

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"rolex/internal/store"
	"strconv"
	"strings"
	"syscall"
)

// Input accepts canonical positive IDs, never paths. Revisions create new
// immutable versions rather than overwriting the approved source file.
func noteRef(op string) (int64, string, bool) {
	kind, args, ok := strings.Cut(op, " ")
	if !ok {
		return 0, "", false
	}
	word, body, has := strings.Cut(args, " ")
	id, e := strconv.ParseInt(word, 10, 64)
	if e != nil || id < 1 || strconv.FormatInt(id, 10) != word {
		return 0, "", false
	}
	if kind == "read" && !has {
		return id, "", true
	}
	if kind == "revise" && has && localOp("note "+body) {
		return id, body, true
	}
	return 0, "", false
}
func (g *Engine) readVersion(t store.Turn, id int64) (string, bool) {
	expected := g.db.NoteDigest(t, id)
	if len(expected) != sha256.Size {
		return "", false
	}
	name := fmt.Sprintf("note-%d.txt", id)
	info, e := g.local.root.Lstat(name)
	if e != nil || !info.Mode().IsRegular() {
		return "", false
	}
	f, e := g.local.root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return "", false
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !os.SameFile(st, info) || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() < 1 || st.Size() > 1024 {
		return "", false
	}
	meta := st.Sys().(*syscall.Stat_t)
	if meta.Nlink != 1 || meta.Uid != uint32(os.Getuid()) {
		return "", false
	}
	b, e := io.ReadAll(io.LimitReader(f, 1025))
	h := sha256.Sum256(b)
	if e != nil || int64(len(b)) != st.Size() || !bytes.Equal(h[:], expected) {
		return "", false
	}
	return string(b), true
}
