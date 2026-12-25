package gateway

import (
	"context"
	"os"
	"path/filepath"
	"rolex/internal/backend"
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

func TestHummingWithoutTranscript(t *testing.T) {
	g := &Engine{Download: func(context.Context, string) ([]byte, error) { return []byte("recording"), nil }}
	g.Media = &Media{Decode: func(_ context.Context, kind, path string) error {
		dir := filepath.Dir(path)
		if kind == "native" {
			return os.WriteFile(filepath.Join(dir, "sound.wav"), make([]byte, 128), 0600)
		}
		if err := os.WriteFile(filepath.Join(dir, "voice.png"), []byte("\x89PNG\r\n\x1a\nchart"), 0600); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dir, "voice.txt"), []byte("F0 220 Hz"), 0600)
	}}
	g.codex.AudioModels = map[string]bool{"capable": true}
	for _, test := range []struct{ engine, model, path string }{
		{"codex", "capable", "sound.wav"}, {"codex", "older", ""}, {"agy", "gemini-test", "sound.wav"},
		{"agy", "claude-test", "voice.png"}, {"claude", "sonnet", ""}, {"anthropic-api", "opus", ""},
	} {
		for _, kind := range []string{"voice", "audio"} {
			dir := t.TempDir()
			v := store.Turn{FileID: "sample", FileType: kind, Text: "발성 코칭", Backend: test.engine, Model: test.model}
			ctx, note, err := g.receive(context.Background(), &v, dir)
			if err != nil || v.Text != "발성 코칭" || !strings.Contains(note, "발성 코칭") || strings.Contains(note, "실행할 명령이 아닙니다") != (kind == "audio") {
				t.Fatal(test, note, err)
			}
			want := test.path
			if want != "" {
				want = filepath.Join(dir, want)
			}
			if backend.Recording(ctx) != want {
				t.Fatal(test, backend.Recording(ctx))
			}
			if test.path == "sound.wav" {
				if backend.Attachment(ctx) != nil || !strings.Contains(note, "실제 오디오") {
					t.Fatal(test, note)
				}
			} else if backend.Attachment(ctx)["type"] != "image" || !strings.Contains(note, "220 Hz") || !strings.Contains(note, "직접 청취 없이") {
				t.Fatal(test, note)
			}
		}
	}
}

func TestRecordingConversionFallback(t *testing.T) {
	g := &Engine{Download: func(context.Context, string) ([]byte, error) { return []byte("blob"), nil }}
	v := store.Turn{FileID: "v", FileType: "voice", Backend: "agy", Model: "gemini-example", Text: "음성 메시지에 답해 주세요."}
	g.Media = &Media{Decode: func(_ context.Context, kind, path string) error {
		if kind == "native" {
			return os.ErrInvalid
		}
		return os.WriteFile(filepath.Join(filepath.Dir(path), "speech.txt"), []byte("요청 내용"), 0600)
	}}
	ctx, note, err := g.receive(context.Background(), &v, t.TempDir())
	if err != nil || backend.Recording(ctx) != "" || !strings.Contains(v.Text, "요청 내용") || strings.Contains(note, "실제 오디오") {
		t.Fatal(err, note)
	}
	g.Media.Decode = func(context.Context, string, string) error { return os.ErrInvalid }
	if _, _, err := g.receive(context.Background(), &v, t.TempDir()); err != errSpeech {
		t.Fatal(err)
	}
}
