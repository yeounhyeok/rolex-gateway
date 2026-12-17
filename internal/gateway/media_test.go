package gateway

import (
	"context"
	"os"
	"path/filepath"
	"rolex/internal/backend/codex"
	"rolex/internal/session"
	"rolex/internal/store"
	"strings"
	"testing"
)

func TestVoiceToModelAndExport(t *testing.T) {
	dir := t.TempDir()
	db := fresh(t, filepath.Join(dir, "state"))
	var seen string
	g := New(db, policy, func(v store.Turn) (session.Stream, error) {
		seen = v.Text
		paths, err := filepath.Glob(filepath.Join(dir, "outgoing", "1-*"))
		if err != nil || len(paths) != 1 {
			t.Fatal("missing export dir")
		}
		must(t, os.WriteFile(filepath.Join(paths[0], "result.csv"), []byte("result"), 0600))
		return stub{}, nil
	})
	defer g.Close()
	g.yolo = true
	g.model = "sonnet"
	g.history = &privateHistory{}
	g.harness = &harness{guards: map[int64]func(context.Context) bool{-20: func(context.Context) bool { return true }}}
	must(t, g.EnableRouting(codex.Config{}))
	g.Download = func(ctx context.Context, id string) ([]byte, error) {
		if id != "note" {
			t.Fatal(id)
		}
		return []byte("voice data"), nil
	}
	var incoming string
	g.Media = &Media{Root: dir, Decode: func(ctx context.Context, kind, path string) error {
		if kind != "voice" {
			t.Fatal(kind)
		}
		incoming = path
		if a := input(t, g, update(2, "추가 설명")); a.Stop || !a.Queued {
			t.Fatal("voice dropped")
		}
		return os.WriteFile(filepath.Join(filepath.Dir(path), "speech.txt"), []byte("서버 상태 확인 부탁해"), 0600)
	}}
	u := update(1, "음성 메시지에 답해 주세요.")
	u.Message.FileID, u.Message.FileType = "note", "voice"
	input(t, g, u)
	must(t, g.Work(context.Background()))
	d := deliver(t, g, 101)
	if d.Export == "" || !strings.Contains(seen, "서버 상태 확인 부탁해") {
		t.Fatal("missing voice or export")
	}
	if _, err := os.Stat(filepath.Join(dir, "outgoing", d.Export)); !os.IsNotExist(err) {
		t.Fatal("export left behind")
	}
	if _, err := os.Stat(incoming); !os.IsNotExist(err) {
		t.Fatal("voice left behind")
	}
}
func TestLocalVoiceDecoder(t *testing.T) {
	f := os.Getenv("ROLEX_TEST_OGG")
	if f == "" {
		t.SkipNow()
	}
	home, err := os.UserHomeDir()
	must(t, err)
	decoder, err := filepath.Abs("../../deploy/media.py")
	must(t, err)
	g := &Engine{Media: &Media{Root: filepath.Join(home, ".rolex"), Python: filepath.Join(home, ".local/share/rolex/stt/bin/python"), Decoder: decoder}, Download: func(context.Context, string) ([]byte, error) { return os.ReadFile(f) }}
	v := store.Turn{FileID: "test", FileType: "voice"}
	_, _, err = g.receive(context.Background(), &v, t.TempDir())
	must(t, err)
	if !strings.Contains(strings.ToLower(v.Text), "server status") {
		t.Fatal("transcription mismatch")
	}
}
