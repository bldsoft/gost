package server

import (
	"context"
	"errors"
	"sync"
)

var errRunnerAlreadyRunning = errors.New("runner already running")

func NewContextAsyncRunner(run func(context.Context) error) AsyncRunner {
	return &contextAsyncRunner{
		run: run,
	}
}

type CauseStoppableRunner interface {
	AsyncRunner
	StopWithCause(ctx context.Context, cause error) error
}

type contextAsyncRunner struct {
	run func(context.Context) error

	mu     sync.Mutex
	active *contextRun
}

type contextRun struct {
	cancel context.CancelCauseFunc
	done   chan struct{}
}

func (r *contextAsyncRunner) Run() error {
	r.mu.Lock()
	if r.active != nil {
		r.mu.Unlock()

		return errRunnerAlreadyRunning
	}
	ctx, cancel := context.WithCancelCause(context.Background())
	run := &contextRun{cancel: cancel, done: make(chan struct{})}
	r.active = run
	r.mu.Unlock()

	defer func() {
		cancel(nil)
		r.mu.Lock()
		r.active = nil
		close(run.done)
		r.mu.Unlock()
	}()

	return r.run(ctx)
}

func (r *contextAsyncRunner) Stop(ctx context.Context) error {
	return r.StopWithCause(ctx, context.Canceled)
}

func (r *contextAsyncRunner) StopWithCause(ctx context.Context, cause error) error {
	r.mu.Lock()
	run := r.active
	r.mu.Unlock()
	if run == nil {
		return nil
	}
	run.cancel(cause)

	select {
	case <-run.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
