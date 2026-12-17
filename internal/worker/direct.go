package worker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"rolex/internal/backend/claude"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"sync"
	"time"
)

// Two independent chat consumers, plus a job consumer. SQLite serializes
// turns of the same conversation. No externally accessible injection socket.
func Direct(ctx context.Context, g *gateway.Engine) (func(), func()) {
	var wg sync.WaitGroup
	var pulses []chan struct{}
	for _, lane := range []store.Lane{store.Chat, store.Chat, store.Jobs} {
		wake := make(chan struct{}, 1)
		pulses = append(pulses, wake)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				err := g.WorkLane(ctx, lane)
				if err == nil {
					continue
				}
				if !errors.Is(err, sql.ErrNoRows) {
					class := "internal"
					if errors.Is(err, claude.ErrProtocol) {
						class = "cli_protocol"
					}
					fmt.Fprintf(os.Stderr, "worker lane=%d error=%s\n", lane, class)
				}
				select {
				case <-ctx.Done():
					return
				case <-wake:
				case <-time.After(2 * time.Second):
				}
			}
		}()
	}
	return func() {
		for _, c := range pulses {
			select {
			case c <- struct{}{}:
			default:
			}
		}
	}, wg.Wait
}
