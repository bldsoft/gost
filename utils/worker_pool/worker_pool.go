package workerpool

import (
	"context"
	"sync"
	"sync/atomic"
)

const (
	workPoolTaskChannelSize = 1 << 16
	workPoolMaxWorkers      = 1 << 16
)

type WorkerPool struct {
	workerN   int64
	taskC     chan func()
	taskCOnce sync.Once

	stopWorkerC chan struct{}

	wg sync.WaitGroup

	mu        sync.RWMutex
	closed    bool
	drainDone chan struct{}
}

func (wp *WorkerPool) WithTaskChannel(taskC chan func()) {
	wp.taskC = taskC
}

func (wp *WorkerPool) SetWorkerN(n int64) *WorkerPool {
	n = max(0, n)

	wp.mu.Lock()
	defer wp.mu.Unlock()

	if wp.closed {
		return wp
	}

	if wp.stopWorkerC == nil {
		wp.stopWorkerC = make(chan struct{}, workPoolMaxWorkers)
	}

	if diff := n - wp.workerN; diff > 0 {
		for range diff {
			wp.startWorker()
		}
	} else {
		for range -diff {
			wp.stopWorkerC <- struct{}{}
		}
	}
	atomic.StoreInt64(&wp.workerN, n)

	return wp
}

func (wp *WorkerPool) WorkerN() int64 {
	return atomic.LoadInt64(&wp.workerN)
}

func (wp *WorkerPool) taskChan(capacity int) chan func() {
	wp.taskCOnce.Do(func() {
		if wp.taskC == nil {
			wp.taskC = make(chan func(), capacity)
		}
	})

	return wp.taskC
}

func (wp *WorkerPool) Group(ctx context.Context) *Group {
	return newGroup(wp, ctx)
}

// do not push on closed worker pool
func (wp *WorkerPool) In() chan<- func() {
	return wp.taskChan(workPoolTaskChannelSize)
}

func (wp *WorkerPool) startWorker() {
	wp.wg.Go(func() {
		for {
			select {
			case <-wp.stopWorkerC:
				return
			case f, ok := <-wp.taskChan(workPoolTaskChannelSize):
				if !ok {
					return
				}
				f()
			}
		}
	})
}

func (wp *WorkerPool) CloseAndWait() {
	wp.Close()
	wp.Wait()
}

// Close stops accepting tasks and lets queued tasks finish in the background.
func (wp *WorkerPool) Close() {
	wp.mu.Lock()
	defer wp.mu.Unlock()

	if wp.closed {
		return
	}

	wp.closed = true
	tasks := wp.taskChan(0)
	close(tasks)
	if wp.workerN != 0 || len(tasks) == 0 {
		return
	}

	done := make(chan struct{})
	wp.drainDone = done
	go func() {
		defer close(done)
		wp.wg.Wait()
		for task := range tasks {
			task()
		}
	}()
}

func (wp *WorkerPool) Wait() {
	wp.wg.Wait()

	wp.mu.RLock()
	done := wp.drainDone
	wp.mu.RUnlock()
	if done != nil {
		<-done
	}
}
