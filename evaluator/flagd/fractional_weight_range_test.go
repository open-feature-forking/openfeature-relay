package flagd

import (
	"math"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/stretchr/testify/assert"
)

// A weight outside the int64 range must be reported as out of range, not as a fraction: the
// float-to-int conversion of such a value is implementation-defined (MinInt64 on amd64).
func TestFractionalWeightOutsideInt64Range(t *testing.T) {
	log := logger.NewLogger(nil, false)
	tests := map[string]struct {
		weight float64
		errMsg string
	}{
		"1e30":            {1e30, "exceeds maximum allowed value"},
		"2^63":            {math.Exp2(63), "exceeds maximum allowed value"},
		"max float":       {math.MaxFloat64, "exceeds maximum allowed value"},
		"just over int32": {float64(math.MaxInt32) + 1, "exceeds maximum allowed value"},
		"fraction":        {1.5, "weights must be integers"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := parseFractionalEvaluationDistributions(
				[]any{[]any{"a", tt.weight}, []any{"b", 1.0}}, map[string]any{}, log, "f")
			assert.ErrorContains(t, err, tt.errMsg)
		})
	}
	t.Run("below int64 is out of range", func(t *testing.T) {
		_, err := parseFractionalEvaluationDistributions(
			[]any{[]any{"a", -1e30}, []any{"b", 1.0}}, map[string]any{}, log, "f")
		assert.ErrorContains(t, err, "out of range")
	})
}
