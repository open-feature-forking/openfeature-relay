package flagdwasm

import (
	"errors"

	flagdformat "github.com/open-feature-forking/openfeature-relay/configformat/flagd"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
)

// FactoryType names the WASM evaluator.
const FactoryType = "flagd-wasm"

// formatType is the configuration format the evaluator resolves.
const formatType = flagdformat.Type

// Factory creates the WASM evaluator for flagd's configuration format. Its settings are CompilationCacheDirKey and
// ValidationModeKey.
type Factory struct{}

var _ evaluator.Factory = Factory{}

// Type implements evaluator.Factory.
func (Factory) Type() string { return FactoryType }

// ConfigurationFormat implements evaluator.Factory.
func (Factory) ConfigurationFormat() string { return formatType }

// Create implements evaluator.Factory. The evaluator holds a pool of WebAssembly instances and a goroutine that
// watches the store; the runtime closes it.
func (Factory) Create(settings evaluator.Settings) (evaluator.Evaluator, error) {
	if settings.Store == nil || settings.Logger == nil {
		return nil, errors.New("the flagd-wasm evaluator needs a store and a logger")
	}
	s, err := options(settings.Config)
	if err != nil {
		return nil, err
	}
	return newEvaluator(settings.Logger, settings.Store, nil, s)
}

// NewFactory returns the factory of the WASM evaluator, as a generated main of a distribution calls it.
func NewFactory() evaluator.Factory { return Factory{} }
