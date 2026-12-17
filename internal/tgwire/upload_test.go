package tgwire

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"rolex/internal/store"
	"rolex/internal/telegram"
	"sync/atomic"
	"testing"
)

func TestScopedFileUpload(t *testing.T) {
	base := t.TempDir()
	root, e := os.OpenRoot(base)
	if e != nil {
		t.Fatal(e)
	}
	defer root.Close()
	d := store.Delivery{Seq: 1, Source: 24, Scope: telegram.Scope{Kind: "topic", Thread: 7, Chat: -20, Sender: 42}}
	for _, test := range []struct{ ext, method, field string }{{".zip", "sendDocument", "document"}, {".png", "sendPhoto", "photo"}, {".mp4", "sendVideo", "video"}, {".ogg", "sendVoice", "voice"}, {".m4a", "sendAudio", "audio"}, {".gif", "sendAnimation", "animation"}} {
		name := "결과" + test.ext
		if err := os.WriteFile(filepath.Join(base, name), []byte("testdata"), 0600); err != nil {
			t.Fatal(err)
		}
		var count atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := count.Add(1)
			f, meta, err := r.FormFile(test.field)
			if err != nil {
				t.Error(err)
				w.WriteHeader(400)
				return
			}
			defer f.Close()
			b, _ := io.ReadAll(f)
			if meta.Filename != name || string(b) != "testdata" || r.URL.Path != "/"+test.method || r.FormValue("chat_id") != "-20" || r.FormValue("message_thread_id") != "7" || r.FormValue("reply_parameters") != `{"allow_sending_without_reply":false,"message_id":24}` {
				t.Error("wrong file, method or destination")
			}
			if n == 3 {
				w.WriteHeader(500)
				return
			}
			fmt.Fprintf(w, `{"ok":true,"result":{"message_id":222,"chat":{"id":-20},"message_thread_id":%d,"reply_to_message":{"message_id":24}}}`, n+6)
		}))
		c, _ := New(fakeToken)
		c.endpoint = srv.URL + "/"
		if err := c.Upload(context.Background(), d, root, name); err != nil {
			t.Fatal(err)
		}
		for j := 0; j < 2; j++ {
			if c.Upload(context.Background(), d, root, name) == nil {
				t.Fatal("wrong thread or HTTP error accepted")
			}
		}
		if e := os.Symlink(name, filepath.Join(base, "link"+test.ext)); e != nil {
			t.Fatal(e)
		}
		for _, bad := range []string{"../" + name, "link" + test.ext, ".hidden", "abc\r\n"} {
			if c.Upload(context.Background(), d, root, bad) == nil {
				t.Fatal("unsafe name")
			}
		}
		srv.Close()
		if count.Load() != 3 {
			t.Fatal("replayed or unsafe upload", count.Load())
		}
	}
}

func TestTelegramFileDownload(t *testing.T) {
	for _, path := range []string{"voice/file_42.oga", "documents/file_1", "documents/file_1.tar.gz", "../bad", "/bad", "docs//bad", "docs/%2e%2e/bad"} {
		valid := path == "voice/file_42.oga" || path == "documents/file_1" || path == "documents/file_1.tar.gz"
		var gets atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/botTEST/getFile":
				fmt.Fprintf(w, `{"ok":true,"result":{"file_path":%q,"file_size":4}}`, path)
			case "/file/botTEST/" + path:
				gets.Add(1)
				fmt.Fprint(w, "data")
			default:
				t.Error("unexpected path")
				w.WriteHeader(400)
			}
		}))
		c, _ := New(fakeToken)
		c.endpoint = srv.URL + "/botTEST/"
		b, e := c.Download(context.Background(), "f")
		srv.Close()
		if (e == nil) != valid || (string(b) == "data") != valid || (gets.Load() == 1) != valid {
			t.Fatal(path, e)
		}
	}
}
