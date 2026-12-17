package worker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"rolex/internal/backend"
	"rolex/internal/gateway"
	"rolex/internal/store"
	"sync"
	"time"
)

// Four general chat workers, a reserved research worker and two job workers.
// The store serializes each sender/topic/job, including across lanes.
func Direct(ctx context.Context, g *gateway.Engine) (func(), func()) {
	var wg sync.WaitGroup
	var pulses []chan struct{}
	for _, lane := range []store.Lane{store.Chat, store.Chat, store.Chat, store.Chat, store.Research, store.Jobs, store.Jobs} {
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
					if errors.Is(err, backend.ErrProtocol) {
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
