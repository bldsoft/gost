package server

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

func TestContextAsyncRunnerStopAfterPartialStartup(t *testing.T) {
	startErr := errors.New("first job could not start")
	runner := NewContextAsyncRunner(func(context.Context) error {
		t.Error("second job ran after startup failed")

		return nil
	})
	chain := NewAsyncJobChain(NewAsyncJob(func() error { return startErr }, nil), runner)

	require.ErrorIs(t, chain.Run(), startErr)
	require.NoError(t, chain.Stop(t.Context()))
}

func TestContextAsyncRunnerRunLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan context.Context, 2)
		finish := make(chan struct{})
		defer close(finish)
		runner := NewContextAsyncRunner(func(ctx context.Context) error {
			started <- ctx
			<-finish

			return context.Cause(ctx)
		}).(CauseStoppableRunner)
		stopCause := errors.New("stopping job")

		for range 2 {
			runDone := make(chan error, 1)
			go func() { runDone <- runner.Run() }()
			runCtx := <-started
			require.NoError(t, runCtx.Err())

			overlap := make(chan error, 1)
			go func() { overlap <- runner.Run() }()
			synctest.Wait()
			require.Len(t, overlap, 1)
			require.ErrorIs(t, <-overlap, errRunnerAlreadyRunning)

			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			err := runner.StopWithCause(ctx, stopCause)
			cancel()
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.ErrorIs(t, context.Cause(runCtx), stopCause)

			stopDone := make(chan error, 1)
			go func() { stopDone <- runner.Stop(t.Context()) }()
			synctest.Wait()
			require.Empty(t, stopDone)

			finish <- struct{}{}
			require.ErrorIs(t, <-runDone, stopCause)
			require.NoError(t, <-stopDone)
		}
	})
}
