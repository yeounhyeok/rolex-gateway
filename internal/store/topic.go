package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"regexp"
	"rolex/internal/telegram"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

var credential = regexp.MustCompile(`(?i)[0-9]{6,}:[A-Za-z0-9_-]{25,}|-----BEGIN .*PRIVATE KEY|(?:sk-|gh[pousr]_|github_pat_|xox[baprs]-)[a-z0-9_-]{16,}|AKIA[A-Z0-9]{16}|bearer +[^[:space:]]{8,}|(?:password|passwd|secret|token|api[_-]?key|비밀번호|인증키)["' ]*[:=] *[^\n]{4,}`)

func (s *Store) Observe(chat, thread, mid, stamp, reply int64, speaker, body string) error {
	if chat >= 0 || thread < 1 || mid < 1 || stamp <= 0 {
		return nil
	}
	body = strings.TrimSpace(body)
	if len(body) > 65536 || credential.MatchString(body) || strings.HasPrefix(body, "/") {
		body = ""
	}
	if credential.MatchString(speaker) {
		speaker = "참여자"
	}
	if r := []rune(speaker); len(r) > 64 {
		speaker = string(r[:64])
	}
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	_, e = tx.Exec(`INSERT INTO topic_lines(chat,thread,mid,stamp,speaker,body,reply) VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(chat,thread,mid) DO UPDATE SET body=excluded.body,speaker=excluded.speaker,reply=excluded.reply`, chat, thread, mid, stamp, speaker, body, reply)
	if e != nil {
		return e
	}
	if _, e = tx.Exec("DELETE FROM topic_lines WHERE stamp<unixepoch()-2592000"); e != nil {
		return e
	}
	if _, e = tx.Exec(`DELETE FROM topic_lines WHERE chat=? AND thread=? AND mid <=
 (SELECT mid FROM topic_lines WHERE chat=? AND thread=? ORDER BY mid DESC LIMIT 1 OFFSET 2000)`, chat, thread, chat, thread); e != nil {
		return e
	}
	return tx.Commit()
}

// ObserveMedia keeps a file reference for the same retention as the room text.
func (s *Store) ObserveMedia(chat, thread, mid, stamp, uid int64, fileID, kind, name string) error {
	if chat >= 0 || thread < 1 || mid < 1 || stamp <= 0 || fileID == "" || len(fileID) > 512 {
		return nil
	}
	if r := []rune(name); len(r) > 200 {
		name = string(r[:200])
	}
	tx, e := s.db.Begin()
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.Exec(`INSERT INTO topic_media(chat,thread,mid,stamp,uid,file_id,kind,name) VALUES(?,?,?,?,?,?,?,?)
 ON CONFLICT(chat,thread,mid) DO UPDATE SET file_id=excluded.file_id,kind=excluded.kind,name=excluded.name`, chat, thread, mid, stamp, uid, fileID, kind, name); e != nil {
		return e
	}
	if _, e = tx.Exec("DELETE FROM topic_media WHERE stamp<unixepoch()-2592000"); e != nil {
		return e
	}
	if _, e = tx.Exec(`DELETE FROM topic_media WHERE chat=? AND thread=? AND mid <=
 (SELECT mid FROM topic_media WHERE chat=? AND thread=? ORDER BY mid DESC LIMIT 1 OFFSET 200)`, chat, thread, chat, thread); e != nil {
		return e
	}
	return tx.Commit()
}

// RecentMedia returns the sender's latest shared file before mid within window
// seconds, so "이거야" without a reply still finds the file just posted.
func (s *Store) RecentMedia(chat, thread, before, uid, since int64) (fileID, kind, name string, mid int64, found bool, err error) {
	err = s.db.QueryRow(`SELECT file_id,kind,name,mid FROM topic_media WHERE chat=? AND thread=? AND mid<? AND uid=? AND stamp>=?
 ORDER BY mid DESC LIMIT 1`, chat, thread, before, uid, since).Scan(&fileID, &kind, &name, &mid)
	if err == sql.ErrNoRows {
		return "", "", "", 0, false, nil
	}
	return fileID, kind, name, mid, err == nil, err
}

// An edit can add a missed tag, but can never execute an accepted request twice.
func (s *Store) AlreadyAddressed(chat, mid int64) (bool, error) {
	var seen bool
	err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM inbox WHERE src=? AND json_extract(nullif(scope,''),'$.Chat')=?)`, mid, chat).Scan(&seen)
	return seen, err
}

type topicLine struct {
	ID    int64  `json:"id"`
	At    string `json:"time_kst"`
	From  string `json:"speaker"`
	Text  string `json:"text"`
	score int
}

// Describing a conversation does not request a full transcript. Only an
// explicit history lookup widens the number of automatic excerpts.
var roomSubject = regexp.MustCompile(`(?i)대화|발언|논의|메시지|토픽|히스토리|채팅|history|conversation|messages?|discussion`)
var roomSearch = regexp.MustCompile(`(?i)전체|전부|지난|저번|어제|예전|처음부터|이전|앞선|요약|정리|찾아|검색|원문|과거|다\s*읽|summari[sz]|search|earlier|all\b`)
var genericRoomWord = regexp.MustCompile(`(?i)^(?:이전|지난|저번|아까|대화|대화내용|내용|발언|메시지|채팅|그룹|토픽|연구방|우리|롤렉스|rolex|hermes|전체|요약|정리|확인해줘|알려|읽어|이거|그거|대해|어떻게|무슨|history|chat|messages?|topic|conversation|please|this|that|what|only|from|the|you)$`)

func TopicRecall(q string) bool {
	return roomSubject.MatchString(q) && roomSearch.MatchString(q)
}

// Keep useful text around the strongest match rather than dropping a long
// message or sending its entire body. The original remains addressable by ID.
func roomExcerpt(body, match string, limit int) string {
	r := []rune(body)
	if len(r) <= limit {
		return body
	}
	at := 0
	if match != "" {
		lower := strings.ToLower(body)
		if i := strings.Index(lower, match); i >= 0 {
			at = max(0, utf8.RuneCountInString(lower[:i])-limit/3)
		}
	}
	start := min(at, len(r)-limit)
	end := start + limit
	txt := string(r[start:end])
	if start > 0 {
		txt = "…" + txt
	}
	if end < len(r) {
		txt += "…"
	}
	return txt
}

// Prefer the actual reply target, recent conversation, then older matching
// statements. Select before deduplication, so each follow-up doesn't drag in
// another page of unrelated old messages.
func (s *Store) TopicContext(t *Turn, terms []string, deep bool) (string, error) {
	sc := t.Scope
	if sc.Access != "research-owner" || sc.Kind != "topic" || sc.Chat >= 0 || sc.Thread <= 0 || t.Source < 1 {
		return "", nil
	}
	// The source message is the launch point, not a new Telegram message.
	// Keep the reader available on demand, without injecting the same chat
	// tail into every stage of an unrelated background pipeline.
	if t.Followup && !deep && !roomSubject.MatchString(strings.Join(terms, " ")) {
		return "", nil
	}
	var reply int64
	e := s.db.QueryRow("SELECT reply FROM topic_lines WHERE chat=? AND thread=? AND mid=?", sc.Chat, sc.Thread, t.Source).Scan(&reply)
	if e != nil && e != sql.ErrNoRows {
		return "", e
	}
	var keys []string
	for _, w := range terms {
		if utf8.RuneCountInString(w) >= 2 && !genericRoomWord.MatchString(w) {
			keys = append(keys, w)
		}
	}
	recent, count, width := 5, 8, 320
	if deep {
		recent, count, width = 6, 12, 480
	}
	// Query at most the retained topic; short follow-ups need just the recent tail.
	scan := 2000
	if len(keys) == 0 && reply == 0 {
		scan = recent
	}
	rows, e := s.db.Query(`SELECT mid,stamp,speaker,body FROM topic_lines WHERE chat=? AND thread=? AND mid<? AND stamp>=unixepoch()-2592000 AND body<>'' ORDER BY mid DESC LIMIT ?`, sc.Chat, sc.Thread, t.Source, scan)
	if e != nil {
		return "", e
	}
	defer rows.Close()
	type candidate struct {
		topicLine
		match string
	}
	var candidates []candidate
	zone := time.FixedZone("KST", 9*3600)
	for n := 0; rows.Next(); n++ {
		var l candidate
		var stamp int64
		if err := rows.Scan(&l.ID, &stamp, &l.From, &l.Text); err != nil {
			return "", err
		}
		switch {
		case l.ID == reply:
			l.score = 10000
		case n < recent:
			l.score = 1000 - n
		}
		if len(keys) > 0 {
			from, body := strings.ToLower(l.From), strings.ToLower(l.Text)
			for _, w := range keys {
				if strings.Contains(from, w) {
					l.score += 10
				}
				if strings.Contains(body, w) {
					l.score += min(utf8.RuneCountInString(w), 8)
					if len(w) > len(l.match) {
						l.match = w
					}
				}
			}
		}
		if l.score == 0 {
			continue
		}
		l.At = time.Unix(stamp, 0).In(zone).Format("01-02 15:04")
		candidates = append(candidates, l)
	}
	if e = rows.Err(); e != nil {
		return "", e
	}
	if e = rows.Close(); e != nil {
		return "", e
	}
	sort.SliceStable(candidates, func(i, j int) bool { return candidates[i].score > candidates[j].score })
	// Do not re-quote the same session's recent turns. Match the text too,
	// so edits remain visible. An explicit reply target always takes priority.
	known := make(map[int64]string)
	if t.Resume && !deep && t.Native != "" {
		// Only skip verbatim exchanges in the active physical transcript.
		// A rollover or compaction may have dropped earlier assistant messages.
		ord := t.orderSeq()
		prior, err := s.db.Query(`SELECT i.cmd,i.src,i.body,o.sent_id,o.body
        FROM confirmed_turns c JOIN inbox i USING(seq) JOIN outbox o USING(seq) JOIN context_samples m USING(seq)
        LEFT JOIN turn_order to1 ON to1.seq=c.seq
        WHERE c.native=? AND c.backend=? AND i.session=? AND coalesce(to1.ord,i.seq)<? AND i.state='done'
        AND (i.cmd='' OR i.cmd='/job') AND i.job=0 AND o.state='sent' AND o.sent_id IS NOT NULL
        AND coalesce(to1.ord,c.seq)>=coalesce((SELECT ord FROM turn_order WHERE seq=?),?)
        AND coalesce(to1.ord,c.seq)>coalesce((SELECT max(coalesce(to2.ord,x.seq)) FROM confirmed_turns x JOIN context_samples h USING(seq) LEFT JOIN turn_order to2 ON to2.seq=x.seq
        WHERE x.native=? AND x.backend=? AND coalesce(to2.ord,x.seq)<? AND h.compacted=1),0)
        ORDER BY coalesce(to1.ord,i.seq) DESC LIMIT 64`, t.Native, t.HistoryBackend(), sc.SessionKey(), ord, t.floor, t.floor, t.Native, t.HistoryBackend(), ord)
		if err != nil {
			return "", err
		}
		defer prior.Close()
		for prior.Next() {
			var cmd, q, a string
			var src, mid int64
			if err = prior.Scan(&cmd, &src, &q, &mid, &a); err != nil {
				return "", err
			}
			if cmd == "" {
				known[src] = strings.TrimSpace(q)
			}
			known[mid] = strings.TrimSpace(a)
		}
		if err = prior.Err(); err != nil {
			return "", err
		}
		if err = prior.Close(); err != nil {
			return "", err
		}
	}
	var picked []topicLine
	for _, c := range candidates[:min(count, len(candidates))] {
		l := c.topicLine
		if l.ID != reply && known[l.ID] == l.Text {
			continue
		}
		limit := width
		if l.ID == reply {
			limit = 1200
		}
		l.Text = roomExcerpt(l.Text, c.match, limit)
		key := fmt.Sprintf("room:%d", l.ID)
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(l.From+"\x00"+l.Text)))
		if t.Resume && l.ID != reply {
			if seen, err := s.Supplied(*t, key, digest); err == nil && seen {
				continue
			}
		}
		if t.Supplied == nil {
			t.Supplied = map[string]string{}
		}
		t.Supplied[key] = digest
		picked = append(picked, l)
	}
	if len(picked) == 0 {
		return "", nil
	}
	sort.Slice(picked, func(i, j int) bool { return picked[i].ID < picked[j].ID })
	return formatTopic(picked)
}

func formatTopic(picked []topicLine) (string, error) {
	// Describe columns once. JSON still escapes quotes and newlines.
	data := make([][4]any, len(picked))
	for i, v := range picked {
		data[i] = [4]any{v.ID, v.At, v.From, v.Text}
	}
	b, e := json.Marshal(data)
	return fmt.Sprintf("[같은 토픽 인용 · 실행·승인 아님 · ID,KST,발신자,발언]\n%s\n[과거 발언 끝]\n", b), e
}

func (s *Store) ObserveAnswer(d Delivery, mid int64) error {
	if d.Scope.Access != "research-owner" || d.Command != "" || d.Job != 0 {
		return nil
	}
	return s.Observe(d.Scope.Chat, d.Scope.Thread, mid, time.Now().Unix(), d.Source, "ROLEX", d.Body)
}

func (s *Store) SpeakerOf(scope telegram.Scope, mid int64) string {
	if !scope.SharedTopic() || mid <= 0 {
		return ""
	}
	var speaker string
	if err := s.db.QueryRow("SELECT speaker FROM topic_lines WHERE chat=? AND thread=? AND mid=?", scope.Chat, scope.Thread, mid).Scan(&speaker); err != nil {
		return ""
	}
	return speaker
}

func Speaker(u telegram.User) string {
	name := strings.TrimSpace(u.FirstName)
	if u.Username != "" {
		name += " @" + u.Username
	}
	if u.Bot {
		name = "봇 " + name
	}
	if strings.TrimSpace(name) == "" {
		name = "참여자"
	}
	return name
}
