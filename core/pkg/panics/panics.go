// Package panics contains a panic of a component the runtime calls: a configuration format, an event sink, a fetch
// trigger. The panic becomes an error that carries its stack, and a counter records it.
package panics

import (
	"context"
	"fmt"
	"runtime/debug"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/telemetry"
)

// Metric counts the panics the runtime contained, with the attribute component.
const Metric = "feature_flag.flagd.panics_recovered"

// Components that are contained.
const (
	ConfigurationFormat = "configuration_format"
	EventSink           = "event_sink"
	FetchTrigger        = "fetch_trigger"
)

// Error is a panic that was recovered.
type Error struct {
	Value any
	Stack []byte
}

func (e *Error) Error() string { return fmt.Sprintf("panic: %v", e.Value) }

// Run calls fn and returns its error. A panic of fn is returned as an *Error with the stack at the panic.
func Run(fn func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = &Error{Value: v, Stack: debug.Stack()}
		}
	}()
	return fn()
}

// Counter counts contained panics. A nil Counter counts nothing.
type Counter struct{ c telemetry.Int64Counter }

// NewCounter creates the counter on meter.
func NewCounter(meter telemetry.Meter) *Counter {
	return &Counter{c: meter.Int64Counter(Metric,
		telemetry.WithDescription("Panics of components that the runtime contained"), telemetry.WithUnit("{panic}"))}
}

// Add counts one panic of component.
func (c *Counter) Add(component string) {
	if c == nil {
		return
	}
	c.c.Add(context.Background(), 1, telemetry.String("component", component))
}
