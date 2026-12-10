package backoff

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/common/clock"
	"github.com/cadence-workflow/shard-manager/common/types"
)

type someError struct{}

func (e *someError) Error() string {
	return "Some Error"
}

func newFastRetryPolicy(maxAttempts int) *ExponentialRetryPolicy {
	policy := NewExponentialRetryPolicy(time.Millisecond)
	policy.SetMaximumInterval(5 * time.Millisecond)
	policy.SetMaximumAttempts(maxAttempts)
	return policy
}

func TestThrottleRetryDo(t *testing.T) {
	errFifthAttempt := errors.New("fifth attempt error")
	errFatal := errors.New("non-retryable error")

	tests := []struct {
		name          string
		maxAttempts   int
		isRetryable   IsRetryable
		op            func(attempt int) error
		wantErr       error
		wantAnyErr    bool
		wantCallCount int
	}{
		{
			name:        "succeeds after retries",
			maxAttempts: 10,
			isRetryable: func(error) bool { return true },
			op: func(attempt int) error {
				if attempt == 5 {
					return nil
				}
				return &someError{}
			},
			wantCallCount: 5,
		},
		{
			name:        "fails after exhausting max attempts",
			maxAttempts: 5,
			isRetryable: func(error) bool { return true },
			op: func(attempt int) error {
				if attempt == 7 {
					return nil
				}
				return &someError{}
			},
			wantAnyErr:    true,
			wantCallCount: 6,
		},
		{
			name:        "returns previous error when attempts exhausted",
			maxAttempts: 5,
			isRetryable: func(error) bool { return true },
			op: func(attempt int) error {
				if attempt == 5 {
					return errFifthAttempt
				}
				return &someError{}
			},
			wantErr:       errFifthAttempt,
			wantCallCount: 6,
		},
		{
			name:        "retries matching error predicate until success",
			maxAttempts: 10,
			isRetryable: func(err error) bool {
				_, ok := err.(*someError)
				return ok
			},
			op: func(attempt int) error {
				if attempt == 5 {
					return nil
				}
				return &someError{}
			},
			wantCallCount: 5,
		},
		{
			name:        "stops immediately on excluded error via IgnoreErrors",
			maxAttempts: 10,
			isRetryable: nil,
			op: func(int) error {
				return errFatal
			},
			wantErr:       errFatal,
			wantCallCount: 1,
		},
		{
			name:        "returns previous error when subsequent attempt is non-retryable",
			maxAttempts: 10,
			isRetryable: func(err error) bool {
				_, ok := err.(*someError)
				return ok
			},
			op: func(attempt int) error {
				if attempt == 2 {
					return errFatal
				}
				return &someError{}
			},
			wantErr:       &someError{},
			wantCallCount: 2,
		},
		{
			name:        "default options do not retry errors",
			maxAttempts: 10,
			isRetryable: nil,
			op: func(int) error {
				return &someError{}
			},
			wantErr:       &someError{},
			wantCallCount: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			opts := []ThrottleRetryOption{
				WithRetryPolicy(newFastRetryPolicy(tt.maxAttempts)),
			}
			if tt.isRetryable != nil {
				opts = append(opts, WithRetryableError(tt.isRetryable))
			} else if tt.wantErr == errFatal {
				opts = append(opts, WithRetryableError(IgnoreErrors([]error{errFatal})))
			}

			tr := NewThrottleRetry(opts...)
			calls := 0
			err := tr.Do(context.Background(), func(context.Context) error {
				calls++
				return tt.op(calls)
			})

			assert.Equal(t, tt.wantCallCount, calls)
			switch {
			case tt.wantErr != nil:
				require.Error(t, err)
				assert.Equal(t, tt.wantErr, err)
			case tt.wantAnyErr:
				require.Error(t, err)
			default:
				require.NoError(t, err)
			}
		})
	}
}

func TestThrottleRetryContextExpired(t *testing.T) {
	errFirst := errors.New("first error")

	tests := []struct {
		name          string
		cancelAttempt int
		firstErr      error
		wantErr       error
		wantCalls     int
	}{
		{
			name:          "expired on first retry returns first error",
			cancelAttempt: 1,
			firstErr:      &someError{},
			wantErr:       &someError{},
			wantCalls:     1,
		},
		{
			name:          "expired on second retry returns previous error",
			cancelAttempt: 2,
			firstErr:      errFirst,
			wantErr:       errFirst,
			wantCalls:     2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			timeSource := clock.NewMockedTimeSource()
			policy := NewExponentialRetryPolicy(10 * time.Millisecond)
			policy.SetExpirationInterval(NoInterval)

			tr := NewThrottleRetry(
				WithRetryPolicy(policy),
				WithRetryableError(func(error) bool { return true }),
				WithClock(timeSource),
			)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			errCh := make(chan error, 1)
			calls := 0
			go func() {
				errCh <- tr.Do(ctx, func(context.Context) error {
					calls++
					if calls == tt.cancelAttempt {
						cancel()
					}
					if calls == 1 {
						return tt.firstErr
					}
					return &someError{}
				})
			}()

			for attempt := 1; attempt < tt.cancelAttempt; attempt++ {
				timeSource.BlockUntil(1)
				timeSource.Advance(10 * time.Millisecond)
			}

			err := <-errCh
			require.Error(t, err)
			assert.Equal(t, tt.wantErr, err)
			assert.Equal(t, tt.wantCalls, calls)
		})
	}
}

func TestThrottleRetryThrottled(t *testing.T) {
	t.Run("custom throttle error uses throttle policy backoff", func(t *testing.T) {
		timeSource := clock.NewMockedTimeSource()
		throttleErr := errors.New("throttled")

		policy := NewExponentialRetryPolicy(time.Millisecond)
		policy.SetExpirationInterval(NoInterval)
		throttlePolicy := NewExponentialRetryPolicy(time.Second)

		tr := NewThrottleRetry(
			WithRetryPolicy(policy),
			WithRetryableError(func(error) bool { return true }),
			WithThrottlePolicy(throttlePolicy),
			WithThrottleError(func(err error) bool { return errors.Is(err, throttleErr) }),
			WithClock(timeSource),
		)

		ctx, cancel := timeSource.ContextWithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()

		calls := 0
		errCh := make(chan error, 1)
		go func() {
			errCh <- tr.Do(ctx, func(context.Context) error {
				calls++
				if calls == 1 {
					return throttleErr
				}
				return nil
			})
		}()

		// Wait for both ContextWithTimeout and tr.clock.After(throttleBackOff) waiters.
		// Throttle backoff is jittered in [800ms, 1s), so advancing 500ms expires ctx first.
		timeSource.BlockUntil(2)
		timeSource.Advance(500 * time.Millisecond)

		err := <-errCh
		require.Error(t, err)
		assert.Equal(t, throttleErr, err)
		assert.Equal(t, 1, calls)
	})

	t.Run("default throttle detector matches ServiceBusyError", func(t *testing.T) {
		timeSource := clock.NewMockedTimeSource()
		busyErr := &types.ServiceBusyError{Message: "busy"}

		policy := NewExponentialRetryPolicy(time.Millisecond)
		policy.SetExpirationInterval(NoInterval)

		tr := NewThrottleRetry(
			WithRetryPolicy(policy),
			WithRetryableError(func(error) bool { return true }),
			WithClock(timeSource),
		)

		calls := 0
		errCh := make(chan error, 1)
		go func() {
			errCh <- tr.Do(context.Background(), func(context.Context) error {
				calls++
				if calls == 1 {
					return busyErr
				}
				return nil
			})
		}()

		timeSource.BlockUntil(1)
		// Default throttle initial interval is 1s (jittered >= 800ms), so 100ms is not enough.
		timeSource.Advance(100 * time.Millisecond)
		select {
		case err := <-errCh:
			t.Fatalf("expected throttle backoff to still be waiting, got %v", err)
		default:
		}

		timeSource.Advance(time.Second)
		require.NoError(t, <-errCh)
		assert.Equal(t, 2, calls)
	})
}

func TestThrottleRetryCountInContext(t *testing.T) {
	var retryCounts []int
	op := func(ctx context.Context) error {
		retryCount := ctx.Value(retryCountKey).(int)
		retryCounts = append(retryCounts, retryCount)
		if retryCount == 2 {
			return nil
		}
		return &someError{}
	}

	tr := NewThrottleRetry(
		WithRetryPolicy(newFastRetryPolicy(10)),
		WithRetryableError(func(error) bool { return true }),
	)

	err := tr.Do(context.Background(), op)
	require.NoError(t, err)
	assert.Equal(t, []int{0, 1, 2}, retryCounts)
}

func TestConcurrentRetrier(t *testing.T) {
	policy := NewExponentialRetryPolicy(time.Millisecond)
	policy.SetMaximumInterval(10 * time.Millisecond)
	policy.SetMaximumAttempts(4)

	retrier := NewConcurrentRetrier(policy)
	retrier.Failed()
	assert.Equal(t, int64(1), retrier.failureCount)

	retrier.Succeeded()
	assert.Equal(t, int64(0), retrier.failureCount)
	assert.Equal(t, done, retrier.throttleInternal())

	retrier.Failed()
	retrier.Failed()
	assert.Equal(t, int64(2), retrier.failureCount)

	ch := make(chan time.Duration, 3)
	go func() {
		for i := 0; i < 3; i++ {
			ch <- retrier.throttleInternal()
		}
	}()
	for i := 0; i < 3; i++ {
		require.Greater(t, <-ch, time.Duration(0))
	}

	retrier.Succeeded()
	assert.Equal(t, int64(0), retrier.failureCount)

	go func() {
		for i := 0; i < 3; i++ {
			ch <- retrier.throttleInternal()
		}
	}()
	for i := 0; i < 3; i++ {
		require.Equal(t, done, <-ch)
	}
}
