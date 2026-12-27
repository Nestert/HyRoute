package reconcile

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/lardan099/hyroute/internal/srvmgr/model"
	"github.com/lardan099/hyroute/internal/srvmgr/store"
)

type blockedWatchStore struct {
	Store
	started chan context.Context
	release chan struct{}
	round   chan struct{}
}

func (s *blockedWatchStore) JobByID(ctx context.Context, _ int64) (model.Job, error) {
	s.started <- ctx
	select {
	case <-ctx.Done():
		return model.Job{}, ctx.Err()
	case <-s.release:
		return model.Job{}, store.ErrNotFound
	}
}

// Keep the first round in progress. An early watch can hold a server
// lock that the round itself needs, so cancellation cannot wait for it.
func (s *blockedWatchStore) ListServers(ctx context.Context) ([]model.Server, error) {
	select {
	case <-s.round:
	case <-s.release:
	}
	return nil, ctx.Err()
}

// A revert can be queued before the goroutine running Run is scheduled.
// Stopping must cancel that watch as well as one registered after startup.
func TestWatchAcrossStartup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db := &blockedWatchStore{
			started: make(chan context.Context, 2),
			release: make(chan struct{}),
			round:   make(chan struct{}),
		}
		defer close(db.release)
		r := &Reconciler{Store: db, Poll: time.Second, Interval: time.Hour, First: time.Second}
		r.await(1, 1)
		early := <-db.started
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() { r.Run(ctx); close(done) }()
		synctest.Wait()
		r.await(2, 2)
		normal := <-db.started
		cancel()
		synctest.Wait()
		if early.Err() == nil || normal.Err() == nil {
			t.Errorf("watches after stop: early %v, normal %v", early.Err(), normal.Err())
		}
		close(db.round)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Error("Run still waiting for a revert after shutdown")
		}
	})
}
