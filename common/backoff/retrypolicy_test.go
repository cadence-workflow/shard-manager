package backoff

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/cadence-workflow/shard-manager/common/clock"
)

func TestNewRetrierPanicsOnNilInputs(t *testing.T) {
	policy := NewExponentialRetryPolicy(time.Second)
	timeSource := clock.NewMockedTimeSource()

	assert.Panics(t, func() {
		NewRetrier(nil, timeSource)
	})
	assert.Panics(t, func() {
		NewRetrier(policy, nil)
	})
}

func TestExponentialRetryPolicySchedules(t *testing.T) {
	tests := []struct {
		name        string
		buildPolicy func() *ExponentialRetryPolicy
		expected    []time.Duration
	}{
		{
			name: "exponential growth capped by maximum interval",
			buildPolicy: func() *ExponentialRetryPolicy {
				p := createPolicy(time.Second)
				p.SetMaximumInterval(10 * time.Second)
				return p
			},
			expected: []time.Duration{
				1 * time.Second,
				2 * time.Second,
				4 * time.Second,
				8 * time.Second,
				10 * time.Second,
				10 * time.Second,
				10 * time.Second,
				10 * time.Second,
				10 * time.Second,
				10 * time.Second,
			},
		},
		{
			name: "constant delay when backoff coefficient is 1",
			buildPolicy: func() *ExponentialRetryPolicy {
				p := createPolicy(2 * time.Second)
				p.SetBackoffCoefficient(1.0)
				return p
			},
			expected: []time.Duration{
				2 * time.Second,
				2 * time.Second,
				2 * time.Second,
				2 * time.Second,
				2 * time.Second,
			},
		},
		{
			name: "stops after maximum attempts",
			buildPolicy: func() *ExponentialRetryPolicy {
				p := createPolicy(time.Second)
				p.SetMaximumAttempts(5)
				return p
			},
			expected: []time.Duration{
				1 * time.Second,
				2 * time.Second,
				4 * time.Second,
				8 * time.Second,
				16 * time.Second,
				done,
			},
		},
		{
			name: "negative initial interval disallows retries",
			buildPolicy: func() *ExponentialRetryPolicy {
				return createPolicy(-time.Second)
			},
			expected: []time.Duration{done},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, _ := createRetrier(tt.buildPolicy())
			for i, expected := range tt.expected {
				next := r.NextBackOff()
				if expected == done {
					require.Equal(t, done, next, "step %d: expected backoff to be done", i)
					continue
				}

				minDelay, maxDelay := getNextBackoffRange(expected)
				require.GreaterOrEqual(t, next, minDelay, "step %d: NextBackOff too low", i)
				require.Less(t, next, maxDelay, "step %d: NextBackOff too high", i)
			}
		})
	}
}

func TestDefaultPublishRetryPolicy(t *testing.T) {
	policy := NewExponentialRetryPolicy(50 * time.Millisecond)
	policy.SetExpirationInterval(time.Minute)
	policy.SetMaximumInterval(10 * time.Second)

	r, timeSource := createRetrier(policy)
	expectedResult := []time.Duration{
		50 * time.Millisecond,
		100 * time.Millisecond,
		200 * time.Millisecond,
		400 * time.Millisecond,
		800 * time.Millisecond,
		1600 * time.Millisecond,
		3200 * time.Millisecond,
		6400 * time.Millisecond,
		10000 * time.Millisecond,
		10000 * time.Millisecond,
		10000 * time.Millisecond,
		10000 * time.Millisecond,
		7250 * time.Millisecond,
		done,
	}

	for i, expected := range expectedResult {
		next := r.NextBackOff()
		if expected == done {
			require.Equal(t, done, next, "step %d: expected backoff to be done", i)
			continue
		}

		minDelay, maxDelay := getNextBackoffRange(expected)
		require.GreaterOrEqual(t, next, minDelay, "step %d: NextBackOff too low", i)
		require.Less(t, next, maxDelay, "step %d: NextBackOff too high", i)
		timeSource.Advance(expected)
	}
}

func TestExponentialRetryPolicyExpiration(t *testing.T) {
	t.Run("elapsed past expiration interval returns done", func(t *testing.T) {
		policy := createPolicy(2 * time.Second)
		policy.SetExpirationInterval(5 * time.Minute)

		r, timeSource := createRetrier(policy)
		timeSource.Advance(6 * time.Minute)

		assert.Equal(t, done, r.NextBackOff())
	})

	t.Run("remaining time clamps next backoff and stops once below initial interval", func(t *testing.T) {
		policy := createPolicy(2 * time.Second)
		policy.SetExpirationInterval(5 * time.Second)

		r, timeSource := createRetrier(policy)

		next := r.NextBackOff()
		minDelay, maxDelay := getNextBackoffRange(2 * time.Second)
		require.GreaterOrEqual(t, next, minDelay)
		require.Less(t, next, maxDelay)

		timeSource.Advance(2 * time.Second)
		next = r.NextBackOff()
		minDelay, maxDelay = getNextBackoffRange(3 * time.Second)
		require.GreaterOrEqual(t, next, minDelay)
		require.Less(t, next, maxDelay)

		// Remaining time is now 1s (< initialInterval 2s), so policy stops retrying.
		timeSource.Advance(2 * time.Second)
		assert.Equal(t, done, r.NextBackOff())
	})
}

func TestExponentialRetryPolicyLongRuns(t *testing.T) {
	tests := []struct {
		name        string
		buildPolicy func() *ExponentialRetryPolicy
	}{
		{
			name: "no max attempts with expiration and max interval",
			buildPolicy: func() *ExponentialRetryPolicy {
				p := createPolicy(50 * time.Millisecond)
				p.SetExpirationInterval(time.Minute)
				p.SetMaximumInterval(10 * time.Second)
				return p
			},
		},
		{
			name: "unbounded policy handles overflow without negative durations",
			buildPolicy: func() *ExponentialRetryPolicy {
				return createPolicy(50 * time.Millisecond)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, timeSource := createRetrier(tt.buildPolicy())
			for i := 0; i < 100; i++ {
				next := r.NextBackOff()
				require.True(t, next > 0 || next == done, "unexpected retry duration: %v", next)
				if next != done {
					timeSource.Advance(next)
				}
			}
		})
	}
}

func TestRetrierReset(t *testing.T) {
	policy := createPolicy(time.Second)
	policy.SetMaximumAttempts(2)
	policy.SetExpirationInterval(5 * time.Second)

	r, timeSource := createRetrier(policy)

	first := r.NextBackOff()
	minDelay, maxDelay := getNextBackoffRange(time.Second)
	require.GreaterOrEqual(t, first, minDelay)
	require.Less(t, first, maxDelay)

	timeSource.Advance(2 * time.Second)
	second := r.NextBackOff()
	minDelay, maxDelay = getNextBackoffRange(2 * time.Second)
	require.GreaterOrEqual(t, second, minDelay)
	require.Less(t, second, maxDelay)

	require.Equal(t, done, r.NextBackOff())

	timeSource.Advance(10 * time.Second)
	r.Reset()

	afterReset := r.NextBackOff()
	minDelay, maxDelay = getNextBackoffRange(time.Second)
	require.GreaterOrEqual(t, afterReset, minDelay)
	require.Less(t, afterReset, maxDelay)
}

func TestMultiPhasesRetryPolicy(t *testing.T) {
	firstPolicy := NewExponentialRetryPolicy(50 * time.Millisecond)
	firstPolicy.SetMaximumAttempts(3)
	secondPolicy := NewExponentialRetryPolicy(2 * time.Second)
	secondPolicy.SetMaximumInterval(128 * time.Second)
	secondPolicy.SetExpirationInterval(5 * time.Minute)
	policy := NewMultiPhasesRetryPolicy(firstPolicy, secondPolicy)

	r, timeSource := createRetrier(policy)
	expectedResult := []time.Duration{
		50 * time.Millisecond,
		100 * time.Millisecond,
		200 * time.Millisecond,
		2 * time.Second,
		4 * time.Second,
		8 * time.Second,
		16 * time.Second,
		32 * time.Second,
		64 * time.Second,
		128 * time.Second,
		45650 * time.Millisecond,
		done,
	}

	for i, expected := range expectedResult {
		next := r.NextBackOff()
		if expected == done {
			require.Equal(t, done, next, "step %d: expected backoff to be done", i)
			continue
		}

		minDelay, maxDelay := getNextBackoffRange(expected)
		require.GreaterOrEqual(t, next, minDelay, "step %d: NextBackOff too low", i)
		require.Less(t, next, maxDelay, "step %d: NextBackOff too high", i)
		timeSource.Advance(expected)
	}
}

func createPolicy(initialInterval time.Duration) *ExponentialRetryPolicy {
	policy := NewExponentialRetryPolicy(initialInterval)
	policy.SetBackoffCoefficient(2)
	policy.SetMaximumInterval(NoInterval)
	policy.SetExpirationInterval(NoInterval)
	policy.SetMaximumAttempts(noMaximumAttempts)

	return policy
}

func createRetrier(policy RetryPolicy) (Retrier, clock.MockedTimeSource) {
	timeSource := clock.NewMockedTimeSourceAt(time.Time{})
	return NewRetrier(policy, timeSource), timeSource
}

func getNextBackoffRange(duration time.Duration) (time.Duration, time.Duration) {
	rangeMin := time.Duration(0.8 * float64(duration))
	return rangeMin, duration
}
