package flagd

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
)

// BenchmarkAcceptFirstDelivery is the first delivery of a 10,000-flag document into an empty store, as at startup:
// static flags and one with targeting. It takes about a fifth of a second per operation, so -short skips it.
func BenchmarkAcceptFirstDelivery(b *testing.B) {
	if testing.Short() {
		b.Skip("10,000 flags per operation")
	}
	const flagCount = 10000
	flags := make([]string, 0, flagCount)
	for i := 0; i < flagCount-1; i++ {
		flags = append(flags, fmt.Sprintf(
			`"static-%05d":{"state":"ENABLED","variants":{"v1":true,"v2":false},"defaultVariant":"v1"}`, i))
	}
	flags = append(flags, `"targeted":{"state":"ENABLED","variants":{"v1":true,"v2":false},"defaultVariant":"v2",`+
		`"targeting":{"if":[{"ends_with":[{"var":"email"},"@example.com"]},"v1",`+
		`{"fractional":[{"var":"targetingKey"},["v1",50],["v2",50]]}]}}`)
	in := configformat.Input{Source: "bench", Data: `{"flags":{` + strings.Join(flags, ",") + `}}`}

	log := logger.NewLogger(nil, false)
	v := NewValidator(log)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		st, err := store.NewStore(log, []string{"bench"})
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if _, err := v.On(st).Accept(context.Background(), in); err != nil {
			b.Fatal(err)
		}
	}
}
