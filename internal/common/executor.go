package common

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// Warning that implements `error` but safe to ignore
type Warning struct {
	Message string
}

// Error the contract for error
func (w Warning) Error() string {
	return w.Message
}

// Warningf create a warning
func Warningf(format string, args ...interface{}) Warning {
	w := Warning{
		Message: fmt.Sprintf(format, args...),
	}
	return w
}

// Executor define contract for the steps of a workflow
type Executor func(ctx context.Context) error

// Conditional define contract for the conditional predicate
type Conditional func(ctx context.Context) bool

// NewInfoExecutor is an executor that logs messages
func NewInfoExecutor(format string, args ...interface{}) Executor {
	return func(ctx context.Context) error {
		logger := Logger(ctx)
		logger.Infof(format, args...)
		return nil
	}
}

// NewDebugExecutor is an executor that logs messages
func NewDebugExecutor(format string, args ...interface{}) Executor {
	return func(ctx context.Context) error {
		logger := Logger(ctx)
		logger.Debugf(format, args...)
		return nil
	}
}

// NewPipelineExecutor creates a new executor from a series of other executors.
// Nil executors are skipped (callers may pass an optional leading step).
func NewPipelineExecutor(executors ...Executor) Executor {
	var rtn Executor
	for _, executor := range executors {
		if executor == nil {
			continue
		}
		if rtn == nil {
			rtn = executor
			continue
		}
		rtn = rtn.Then(executor)
	}
	if rtn == nil {
		return func(_ context.Context) error {
			return nil
		}
	}
	return rtn
}

// NewConditionalExecutor creates a new executor based on conditions
func NewConditionalExecutor(conditional Conditional, trueExecutor Executor, falseExecutor Executor) Executor {
	return func(ctx context.Context) error {
		if conditional(ctx) {
			if trueExecutor != nil {
				return trueExecutor(ctx)
			}
		} else {
			if falseExecutor != nil {
				return falseExecutor(ctx)
			}
		}
		return nil
	}
}

// NewErrorExecutor creates a new executor that always errors out
func NewErrorExecutor(err error) Executor {
	return func(_ context.Context) error {
		return err
	}
}

// IsOnlyCancellation accepts wrapped cancellation but never hides a joined failure.
func IsOnlyCancellation(err error) bool {
	for cause := err; cause != nil; {
		if cause == context.Canceled {
			return true
		}
		if joined, ok := cause.(interface{ Unwrap() []error }); ok {
			if len(joined.Unwrap()) != 1 {
				return false
			}
			cause = joined.Unwrap()[0]
		} else {
			cause = errors.Unwrap(cause)
		}
	}
	return false
}

// NewParallelExecutor creates a new executor from a parallel of other executors
func NewParallelExecutor(parallel int, executors ...Executor) Executor {
	return newParallelExecutor(parallel, false, executors...)
}

// NewParallelFailFastExecutor runs executors in parallel and cancels remaining
// work when the first non-warning error is returned (matrix fail-fast semantics).
func NewParallelFailFastExecutor(parallel int, executors ...Executor) Executor {
	return newParallelExecutor(parallel, true, executors...)
}

func newParallelExecutor(parallel int, failFast bool, executors ...Executor) Executor {
	return func(ctx context.Context) error {
		runCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		var mu sync.Mutex
		var firstErr, canceled, warning error
		var next int
		var wg sync.WaitGroup
		for range min(max(1, parallel), len(executors)) {
			wg.Go(func() {
				for {
					mu.Lock()
					if (failFast && runCtx.Err() != nil) || next == len(executors) {
						mu.Unlock()
						return
					}
					fn := executors[next]
					next++
					mu.Unlock()
					if err := fn(runCtx); err != nil {
						mu.Lock()
						if _, ok := err.(Warning); ok {
							if warning == nil {
								warning = err
							}
						} else {
							// Siblings canceled by fail-fast must not wrap the original sentinel.
							if IsOnlyCancellation(err) {
								if canceled == nil && (!failFast || firstErr == nil) {
									canceled = err
								}
							} else if firstErr == nil {
								firstErr = err
							}
							if failFast {
								cancel()
							}
						}
						mu.Unlock()
					}
				}
			})
		}
		wg.Wait()
		if ctx.Err() != nil {
			canceled = ctx.Err()
		}
		if firstErr != nil {
			if canceled != nil && !errors.Is(firstErr, canceled) {
				return errors.Join(firstErr, canceled)
			}
			return firstErr
		}
		if canceled != nil {
			return canceled
		}
		return warning
	}
}

func NewFieldExecutor(name string, value interface{}, exec Executor) Executor {
	return func(ctx context.Context) error {
		return exec(WithLogger(ctx, Logger(ctx).WithField(name, value)))
	}
}

// ThenError runs then only when the preceding executor returns a non-Warning error.
func (e Executor) ThenError(then func(ctx context.Context, err error) error) Executor {
	return func(ctx context.Context) error {
		err := e(ctx)
		if err != nil {
			switch err.(type) {
			case Warning:
				Logger(ctx).Warning(err.Error())
			default:
				return then(ctx, err)
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
}

// Then runs another executor if this executor succeeds
func (e Executor) Then(then Executor) Executor {
	return func(ctx context.Context) error {
		err := e(ctx)
		if err != nil {
			switch err.(type) {
			case Warning:
				Logger(ctx).Warning(err.Error())
			default:
				return err
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return then(ctx)
	}
}

// Then runs another executor if this executor succeeds
func (e Executor) OnError(then Executor) Executor {
	return func(ctx context.Context) error {
		err := e(ctx)
		if err != nil {
			switch err.(type) {
			case Warning:
				Logger(ctx).Warning(err.Error())
			default:
				return errors.Join(err, then(ctx))
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
}

// If only runs this executor if conditional is true
func (e Executor) If(conditional Conditional) Executor {
	return func(ctx context.Context) error {
		if conditional(ctx) {
			return e(ctx)
		}
		return nil
	}
}

// IfNot only runs this executor if conditional is true
func (e Executor) IfNot(conditional Conditional) Executor {
	return func(ctx context.Context) error {
		if !conditional(ctx) {
			return e(ctx)
		}
		return nil
	}
}

// IfBool only runs this executor if conditional is true
func (e Executor) IfBool(conditional bool) Executor {
	return e.If(func(_ context.Context) bool {
		return conditional
	})
}

// Finally adds an executor to run after other executor
func (e Executor) Finally(finally Executor) Executor {
	return func(ctx context.Context) error {
		err := e(ctx)
		err2 := finally(ctx)
		if err2 != nil {
			return fmt.Errorf("Error occurred running finally: %v (original error: %v)", err2, err)
		}
		return err
	}
}

// Not return an inverted conditional
func (c Conditional) Not() Conditional {
	return func(ctx context.Context) bool {
		return !c(ctx)
	}
}
