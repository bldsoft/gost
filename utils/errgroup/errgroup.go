package errgroup

import (
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"
	"sync"
	"sync/atomic"
)

type Group struct {
	wg  sync.WaitGroup
	err error
	mut sync.Mutex
	pnc atomic.Pointer[panicWrapper]
	sem chan struct{}
}

func (g *Group) SetLimit(n int) {
	if n < 0 {
		g.sem = nil

		return
	}
	if len(g.sem) != 0 {
		panic("errgroup: modify limit while goroutines in the group are still active")
	}
	g.sem = make(chan struct{}, n)
}

func (g *Group) Go(f func() error) {
	if g.sem != nil {
		g.sem <- struct{}{}
	}
	g.wg.Go(func() {
		defer func() {
			if g.sem != nil {
				<-g.sem
			}
		}()
		defer g.recover()

		if _err := f(); _err != nil {
			g.mut.Lock()
			g.err = errors.Join(g.err, _err)
			g.mut.Unlock()
		}
	})
}

func (g *Group) Wait() error {
	g.wg.Wait()

	if pnc := g.pnc.Load(); pnc != nil {
		panic(pnc)
	}

	return g.err
}

func (g *Group) recover() {
	if val := recover(); val != nil {
		p := NewPanic(1, val)
		g.pnc.Store(&p)
	}
}

type panicWrapper struct {
	Value   any
	Callers []uintptr
	Stack   []byte
}

func (w *panicWrapper) Error() string {
	return fmt.Sprintf("panic: %v\nstacktrace:\n%s\n", w.Value, w.Stack)
}

func NewPanic(skip int, value any) panicWrapper {
	var callers [64]uintptr
	n := runtime.Callers(skip, callers[:])

	return panicWrapper{
		Value:   value,
		Callers: callers[:n],
		Stack:   debug.Stack(),
	}
}
