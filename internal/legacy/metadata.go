package legacy

import (
	"context"
	"database/sql"
	"rolex/internal/telegram"
	"strconv"
)

// CheckDM verifies the manifest's sole private route without granting access,
// executing queries on messages, loading credentials or returning identifiers.
func CheckDM(ctx context.Context, home, manifest string, m telegram.Manifest) bool {
	var s telegram.Scope
	for _, v := range m.Routes {
		if v.Kind != "dm" {
			continue
		}
		n, err := strconv.ParseInt(v.Chat, 10, 64)
		if s.Chat != 0 || err != nil || n <= 0 || v.Profile != "main" || v.Chat != v.Sender {
			return false
		}
		s = telegram.Scope{Kind: "dm", Profile: "main", Chat: n, Sender: n, Bot: m.Bot}
	}
	if s.Chat == 0 {
		return false
	}
	r := Reader{Home: home, Manifest: manifest}
	v, key, ok := r.resolve(ctx, s)
	if !ok {
		return false
	}
	db, err := open(r.path(s.Profile))
	if err != nil {
		return false
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return false
	}
	defer tx.Rollback()
	return verified(ctx, tx, v, key, s) && ctx.Err() == nil
}
