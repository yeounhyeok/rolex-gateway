package tgwire

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"rolex/internal/store"
	"strings"
	"syscall"
	"time"
	"unicode"
)

const maxUpload = 50 << 20

// Only a regular, single-link snapshot in the current turn's export directory
// is eligible. Do not support paths or URLs from messages or answer text.
func (c *Client) Upload(ctx context.Context, d store.Delivery, dir *os.Root, name string) error {
	s := d.Scope
	if d.Source <= 0 || d.Seq <= 0 || d.ProgressID != 0 || !(s.Kind == "dm" && s.Chat > 0 && s.Chat == s.Sender && s.Thread == 0 || s.Kind == "topic" && s.Chat < 0 && s.Thread > 0) {
		return errResponse
	}
	if filepath.Base(name) != name || strings.ContainsAny(name, "\\\"") || strings.HasPrefix(name, ".") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errResponse
	}
	initial, e := dir.Lstat(name)
	if e != nil || !initial.Mode().IsRegular() {
		return errResponse
	}
	f, e := dir.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return errResponse
	}
	defer f.Close()
	stat, e := f.Stat()
	if e != nil || !os.SameFile(initial, stat) || !stat.Mode().IsRegular() || stat.Size() <= 0 || stat.Size() > maxUpload || stat.Sys().(*syscall.Stat_t).Nlink != 1 {
		return errResponse
	}
	method, field := "sendDocument", "document"
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png", ".jpg", ".jpeg":
		if stat.Size() <= 10<<20 {
			method, field = "sendPhoto", "photo"
		}
	case ".ogg", ".oga", ".opus":
		method, field = "sendVoice", "voice"
	case ".mp3", ".m4a":
		method, field = "sendAudio", "audio"
	case ".mp4":
		method, field = "sendVideo", "video"
	case ".gif":
		method, field = "sendAnimation", "animation"
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range s.Destination() {
		if e = mw.WriteField(k, fmt.Sprint(v)); e != nil {
			return errResponse
		}
	}
	reply, _ := json.Marshal(map[string]any{"message_id": d.Source, "allow_sending_without_reply": false})
	if mw.WriteField("reply_parameters", string(reply)) != nil {
		return errResponse
	}
	target, e := mw.CreateFormFile(field, name)
	if e != nil {
		return errResponse
	}
	n, e := io.Copy(target, io.LimitReader(f, maxUpload+1))
	if e != nil || n != stat.Size() || mw.Close() != nil {
		return errResponse
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+method, bytes.NewReader(buf.Bytes()))
	if e != nil {
		return errResponse
	}
	req.GetBody = nil
	req.Header.Set("Content-Type", mw.FormDataContentType())
	client := *c.http
	client.Timeout = 90 * time.Second
	resp, e := client.Do(req)
	if e != nil {
		return errResponse
	}
	defer resp.Body.Close()
	var body struct {
		OK     bool
		Result struct {
			ID     int64 `json:"message_id"`
			Chat   struct{ ID int64 }
			Thread int64 `json:"message_thread_id"`
			Topic  bool  `json:"is_topic_message"`
			Reply  *struct {
				ID int64 `json:"message_id"`
			} `json:"reply_to_message"`
		}
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body) != nil || !body.OK {
		return errResponse
	}
	v := body.Result
	if v.ID <= 0 || v.Chat.ID != s.Chat || s.Thread > 1 && v.Thread != s.Thread || v.Topic && (s.Kind != "topic" || v.Thread != s.Thread) || v.Reply != nil && v.Reply.ID != d.Source {
		return errResponse
	}
	return nil
}
