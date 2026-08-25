package worker

import (
	"context"
	"sync"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/logging"
)

// Runner is one background worker.
type Runner interface {
	Name() string
	Run(ctx context.Context) error
}

// Group starts and stops a set of workers together.
type Group struct {
	runners []Runner
	logger  *logging.Logger

	mu      sync.Mutex
	cancel  context.CancelFunc
	done    chan struct{}
	started bool
}

// NewGroup builds a worker group.
func NewGroup(logger *logging.Logger, runners ...Runner) *Group {
	return &Group{runners: runners, logger: logger}
}

// Start launches every worker. Starting twice is rejected so a misconfigured
// bootstrap cannot silently run two copies of the same queue consumer.
func (g *Group) Start(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.started {
		return apperr.New(apperr.CodeFailedPrecondition, "worker group is already running")
	}
	runCtx, cancel := context.WithCancel(ctx)
	g.cancel = cancel
	g.done = make(chan struct{})
	g.started = true

	var wg sync.WaitGroup
	for _, runner := range g.runners {
		wg.Add(1)
		go func(runner Runner) {
			defer wg.Done()
			g.logger.Info(runCtx, "worker started", map[string]string{"worker": runner.Name()})
			if err := runner.Run(runCtx); err != nil && !isShutdown(err) {
				g.logger.Error(runCtx, "worker stopped with an error", map[string]string{
					"worker": runner.Name(),
					"error":  err.Error(),
				})
				return
			}
			g.logger.Info(runCtx, "worker stopped", map[string]string{"worker": runner.Name()})
		}(runner)
	}
	go func() {
		wg.Wait()
		close(g.done)
	}()
	return nil
}

// Stop cancels every worker and waits for them to return, bounded by timeout.
func (g *Group) Stop(timeout time.Duration) error {
	g.mu.Lock()
	cancel := g.cancel
	done := g.done
	started := g.started
	g.started = false
	g.mu.Unlock()

	if !started || cancel == nil {
		return nil
	}
	cancel()
	if timeout <= 0 {
		<-done
		return nil
	}
	select {
	case <-done:
		return nil
	case <-time.After(timeout):
		return apperr.New(apperr.CodeDeadlineExceeded, "workers did not stop before the shutdown deadline")
	}
}
