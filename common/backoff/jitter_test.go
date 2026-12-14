package backoff

import (
	"math/rand"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const jitterSamples = 10000

func TestJitInt64(t *testing.T) {
	t.Run("within jitter bounds", func(t *testing.T) {
		const (
			input       = int64(1048576)
			coefficient = 0.25
			lowerBound  = int64(float64(input) * (1 - coefficient))
			upperBound  = int64(float64(input) * (1 + coefficient))
		)

		for i := 0; i < jitterSamples; i++ {
			result := JitInt64(input, coefficient)
			require.GreaterOrEqual(t, result, lowerBound)
			require.Less(t, result, upperBound)
		}
	})

	t.Run("zero coefficient returns input unchanged", func(t *testing.T) {
		for i := 0; i < jitterSamples; i++ {
			input := rand.Int63()
			require.Equal(t, input, JitInt64(input, 0))
		}
	})

	t.Run("zero input returns zero", func(t *testing.T) {
		assert.Equal(t, int64(0), JitInt64(0, 0.5))
	})

	t.Run("invalid coefficient panics", func(t *testing.T) {
		for _, coeff := range []float64{-0.1, 1.1} {
			assert.Panics(t, func() {
				JitInt64(100, coeff)
			})
		}
	})
}

func TestJitFloat64(t *testing.T) {
	t.Run("within jitter bounds", func(t *testing.T) {
		const (
			input       = 1048576.1048576
			coefficient = 0.16
			lowerBound  = input * (1 - coefficient)
			upperBound  = input * (1 + coefficient)
		)

		for i := 0; i < jitterSamples; i++ {
			result := JitFloat64(input, coefficient)
			require.GreaterOrEqual(t, result, lowerBound)
			require.Less(t, result, upperBound)
		}
	})

	t.Run("zero coefficient returns input unchanged", func(t *testing.T) {
		for i := 0; i < jitterSamples; i++ {
			input := rand.Float64()
			require.Equal(t, input, JitFloat64(input, 0))
		}
	})

	t.Run("zero input returns zero", func(t *testing.T) {
		assert.Equal(t, float64(0), JitFloat64(0, 0.5))
	})

	t.Run("invalid coefficient panics", func(t *testing.T) {
		for _, coeff := range []float64{-0.1, 1.1} {
			assert.Panics(t, func() {
				JitFloat64(100.0, coeff)
			})
		}
	})
}

func TestJitDuration(t *testing.T) {
	t.Run("within jitter bounds", func(t *testing.T) {
		const (
			input       = time.Duration(1099511627776)
			coefficient = 0.1
		)
		lowerBound := time.Duration(int64(float64(input.Nanoseconds()) * (1 - coefficient)))
		upperBound := time.Duration(int64(float64(input.Nanoseconds()) * (1 + coefficient)))

		for i := 0; i < jitterSamples; i++ {
			result := JitDuration(input, coefficient)
			require.GreaterOrEqual(t, result, lowerBound)
			require.Less(t, result, upperBound)
		}
	})

	t.Run("zero coefficient returns duration unchanged", func(t *testing.T) {
		for i := 0; i < jitterSamples; i++ {
			input := time.Duration(rand.Int63())
			require.Equal(t, input, JitDuration(input, 0))
		}
	})

	t.Run("zero duration returns zero", func(t *testing.T) {
		assert.Equal(t, time.Duration(0), JitDuration(0, 0.5))
	})

	t.Run("invalid coefficient panics", func(t *testing.T) {
		for _, coeff := range []float64{-0.01, 1.01} {
			assert.Panics(t, func() {
				JitDuration(time.Second, coeff)
			})
		}
	})
}
