package jobs

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lardan099/hyroute/internal/srvmgr/model"
	"github.com/lardan099/hyroute/internal/srvmgr/store"
)

type delayedLease struct {
	store.Jobs
	started chan struct{}
	release chan struct{}
}

func (d delayedLease) ExtendLease(ctx context.Context, _ int64, _ string, _ time.Time) error {
	close(d.started)
	<-d.release
	return ctx.Err()
}

// The store may still be unwinding a lease write when a stop interrupts
// the current step. Run must not let the caller close the store yet.
func TestJobWaitsForLeaseWriter(t *testing.T) {
	k := simpleKind("wait", Step{Name: "start", Phase: model.JobInstalling, Run: func(ctx context.Context, _ *Env) error {
		<-ctx.Done()
		return ctx.Err()
	}})
	h := newHarness(t, nil, k)
	j, err := h.eng.Submit(t.Context(), k.Name, 0, nil, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		d := delayedLease{Jobs: h.db, started: make(chan struct{}), release: make(chan struct{})}
		h.eng.Store = d
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.eng.runJob(ctx, j.ID)
		}()
		<-d.started
		cancel()
		synctest.Wait()
		select {
		case <-done:
			t.Error("job returned while ExtendLease still held the store")
		default:
		}
		close(d.release)
		<-done
	})
}
