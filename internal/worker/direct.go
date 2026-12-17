package worker

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"rolex/internal/backend"
	"rolex/internal/session"
	"sync"
	"time"
)

// Any free worker takes the oldest runnable turn, regardless of source or job.
func Direct(ctx context.Context, g interface{ Work(context.Context) error }) (func(), func()) {
	var wg sync.WaitGroup
	var pulses []chan struct{}
	for id := range session.DirectCapacity {
		wake := make(chan struct{}, 1)
		pulses = append(pulses, wake)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ctx.Err() == nil {
				err := g.Work(ctx)
				if ctx.Err() != nil {
					return
				}
				if err == nil {
					continue
				}
				if !errors.Is(err, sql.ErrNoRows) {
					class := "internal"
					if errors.Is(err, backend.ErrProtocol) {
						class = "cli_protocol"
					}
					fmt.Fprintf(os.Stderr, "worker id=%d error=%s\n", id, class)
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
