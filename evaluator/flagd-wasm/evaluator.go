package flagdwasm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"runtime/debug"
	"sync"
	"sync/atomic"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	fe "github.com/open-feature/flagd-evaluator/go"
	"github.com/tetratelabs/wazero"
)

// disabled is the state of a disabled flag in flagd's configuration format.
const disabled = "DISABLED"

// Evaluator resolves the flags of flagd's configuration format with flagd-evaluator. It is safe for concurrent use.
type Evaluator struct {
	log    *logger.Logger
	store  *store.Store
	engine *fe.FlagEvaluator
	memo   *memo
	cache  wazero.CompilationCache // the on-disk compilation cache, or nil
	mode   fe.ValidationMode       // flagd-evaluator's validation mode

	cancel    context.CancelFunc
	swept     chan struct{} // closed when the sweep loop has stopped
	closed    atomic.Bool
	closeOnce sync.Once
	closeErr  error
}

var _ evaluator.Evaluator = (*Evaluator)(nil)

// New builds the evaluator over the store with the default settings. Validation is the configuration format's, so
// flagd-evaluator runs in its permissive mode: it evaluates what the format accepted.
func New(log *logger.Logger, st *store.Store) (*Evaluator, error) {
	return newEvaluator(log, st, nil, defaultSettings)
}

// newEvaluator is New with a hook that sees every prepared flag the evaluator forgets, and with the settings.
func newEvaluator(
	log *logger.Logger, st *store.Store, onForget func(...fe.PreparedFlag), s settings,
) (*Evaluator, error) {
	opts := []fe.Option{fe.WithValidationMode(s.mode), fe.WithPoolMin(1)}
	var cache wazero.CompilationCache
	if s.cacheDir != "" {
		var err error
		if cache, err = openCompilationCache(s.cacheDir); err != nil {
			return nil, err
		}
		opts = append(opts, fe.WithCompilationCache(cache))
	}
	engine, err := fe.NewFlagEvaluator(opts...)
	if err != nil {
		if cache != nil {
			_ = cache.Close(context.Background())
		}
		return nil, fmt.Errorf("the flagd-wasm evaluator could not start flagd-evaluator: %w", err)
	}
	// flagd-evaluator returns the garbage of a compilation to the OS itself, but not that of loading the module from
	// the compilation cache, which an idle relay would keep resident until the runtime's forced collection two
	// minutes later. Collect it and give it back to the OS now.
	debug.FreeOSMemory()
	forget := engine.Forget
	if onForget != nil {
		forget = func(flags ...fe.PreparedFlag) {
			onForget(flags...)
			engine.Forget(flags...)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	e := &Evaluator{
		log: log, store: st, engine: engine, memo: newMemo(forget), cache: cache, mode: s.mode,
		cancel: cancel, swept: make(chan struct{}),
	}
	changes := make(chan store.FlagQueryResult, 1)
	st.Watch(ctx, nil, changes)
	go e.sweepLoop(ctx, changes)
	return e, nil
}

// Close stops the store watch and closes flagd-evaluator. Evaluations after Close are GENERAL errors.
func (e *Evaluator) Close() error {
	e.closeOnce.Do(func() {
		e.closed.Store(true)
		e.cancel()
		<-e.swept
		e.closeErr = e.engine.Close()
		if e.cache != nil {
			e.closeErr = errors.Join(e.closeErr, e.cache.Close(context.Background()))
		}
	})
	return e.closeErr
}

// sweepLoop forgets the prepared flags whose fingerprint the store no longer holds, after every change of the
// flags. It drains the watch until the store closes it, so the watch's goroutine never blocks on a send.
func (e *Evaluator) sweepLoop(ctx context.Context, changes <-chan store.FlagQueryResult) {
	defer close(e.swept)
	for range changes {
		if ctx.Err() == nil {
			e.sweep()
		}
	}
}

// sweep keeps the prepared flags whose fingerprint a flagd document of the store still lists.
func (e *Evaluator) sweep() {
	view := e.store.View()
	live := map[string]struct{}{}
	for _, source := range e.store.Sources() {
		for _, d := range view.Documents(formatType, source) {
			if fingerprints, ok := d.Value.(map[string]string); ok {
				for _, fp := range fingerprints {
					live[fp] = struct{}{}
				}
			}
		}
	}
	e.memo.retain(live)
}

// Evaluate implements evaluator.Evaluator with the request handling of evaluator/flagd: a bulk request resolves
// every flag the selector names under the bulk rules (a variant must have the type of the flag's default variant,
// a flag that resolves to none keeps the zero value of that type, and under evaluator.ProtoVersionKey flags whose
// default variant is absent or not a bool, string, number or object are left out).
func (e *Evaluator) Evaluate(
	ctx context.Context, req evaluator.Request, dst []evaluator.Result,
) ([]evaluator.Result, model.Metadata, error) {
	// the memo generation is read before the view, so that a prepared flag of a view a sweep has already passed is
	// not kept (memo.put)
	gen := e.memo.generation()
	view := snapshot{View: e.store.View(), gen: gen}
	if req.Bulk {
		return e.evaluateBulk(ctx, view, req, dst)
	}
	if req.FlagKeys != nil {
		for _, key := range req.FlagKeys {
			dst = e.evaluateSingle(view, req, key, dst)
		}
		return dst, nil, nil
	}
	return e.evaluateSingle(view, req, req.FlagKey, dst), nil, nil
}

// snapshot is the store view of one evaluation and the memo generation read before it.
type snapshot struct {
	store.View
	gen uint64
}

func (e *Evaluator) evaluateSingle(
	view snapshot, req evaluator.Request, key string, dst []evaluator.Result,
) []evaluator.Result {
	flag, metadata, err := view.Get(key, &req.Selector)
	if err != nil {
		return append(dst, notFound(key, metadata))
	}
	return append(dst, e.resolveFlag(view, flag, flag, metadata, req.Context, false))
}

func (e *Evaluator) evaluateBulk(
	ctx context.Context, view snapshot, req evaluator.Request, dst []evaluator.Result,
) ([]evaluator.Result, model.Metadata, error) {
	allFlags, flagSetMetadata, err := view.GetAll(&req.Selector)
	if err != nil {
		return dst, flagSetMetadata, fmt.Errorf("error retrieving flags from the store: %w", err)
	}
	wanted := req.WantedKeys()
	for _, flag := range allFlags {
		if wanted != nil {
			if _, ok := wanted[flag.Key]; !ok {
				continue
			}
		}
		if _, standard := zeroOfDefault(flag); !standard && ctx.Value(evaluator.ProtoVersionKey) != nil {
			continue
		}
		// the flag evaluated is the one a single request for the key reads; the listed entry decides the type
		current, metadata, err := view.Get(flag.Key, &req.Selector)
		if err != nil {
			dst = append(dst, notFound(flag.Key, metadata))
			continue
		}
		result := e.resolveFlag(view, current, flag, metadata, req.Context, true)
		if result.ErrorCode != "" {
			e.log.Error(fmt.Sprintf("bulk evaluation: key: %s returned error: %s", flag.Key, result.ErrorCode))
		}
		dst = append(dst, result)
	}
	return dst, flagSetMetadata, nil
}

func notFound(key string, metadata model.Metadata) evaluator.Result {
	return evaluator.Result{
		FlagKey: key, Reason: model.ErrorReason, ErrorCode: model.FlagNotFoundErrorCode,
		ErrorMessage: model.GetErrorMessage(model.FlagNotFoundErrorCode), Metadata: metadata,
	}
}

// resolveFlag evaluates one flag. In bulk mode the type of typed's default variant decides the type of the result,
// and results that carry no value keep its zero value. The relay answers disabled flags; flagd-evaluator picks the
// variant, reason and flag metadata of every other flag, and the value is the record's value of that variant.
func (e *Evaluator) resolveFlag(
	view snapshot, flag, typed model.Flag, metadata model.Metadata, evalCtx map[string]any, bulk bool,
) evaluator.Result {
	result := evaluator.Result{FlagKey: flag.Key, FlagSet: store.FlagSetID(typed, nil)}
	if bulk {
		result.Value, _ = zeroOfDefault(typed)
	}
	// the host adds the flag's metadata, as evaluator/flagd does: flagd-evaluator's error results carry none
	md := make(model.Metadata, len(metadata)+len(flag.Metadata))
	maps.Copy(md, metadata)
	for key, value := range flag.Metadata {
		if value != nil {
			md[key] = value
		}
	}
	result.Metadata = md

	if flag.State == disabled {
		result.Reason = model.DisabledReason
		return result
	}

	prepared, known, err := e.prepared(view, flag)
	if err != nil {
		if e.closed.Load() {
			// as EvaluatePrepared answers after Close
			return withError(result, model.GeneralErrorCode)
		}
		if !known {
			e.log.Error(fmt.Sprintf("flag %s could not be prepared: %v", flag.Key, err))
		}
		return withError(result, model.ParseErrorCode)
	}
	res := e.engine.EvaluatePrepared(prepared, evalCtx)
	maps.Copy(md, res.FlagMetadata)
	result.Reason = res.Reason
	result.RuleReason = res.Reason == model.DisabledReason

	switch {
	case res.ErrorCode != "":
		e.log.Debug(fmt.Sprintf("flag %s: %s: %s", flag.Key, res.ErrorCode, res.ErrorMessage))
		return withError(result, res.ErrorCode)
	// no variant means no value (code default)
	case res.Variant == "":
		return result
	}
	result.Variant = res.Variant
	value := flag.Variants[res.Variant]
	if value == nil || (bulk && !matchesDefaultType(typed, value)) {
		return withError(result, model.TypeMismatchErrorCode)
	}
	result.Value, result.HasValue = value, true
	return result
}

func withError(result evaluator.Result, code string) evaluator.Result {
	result.ErrorCode = code
	result.ErrorMessage = model.GetErrorMessage(code)
	result.Reason = model.ErrorReason
	result.RuleReason = false
	return result
}

// prepared returns the prepared form of the flag: the memo's under the flag's fingerprint, or a new one. A definition
// flagd-evaluator rejected is remembered under its fingerprint too, so it is validated and reported once per change
// rather than on every request: known says the error is such a remembered rejection.
func (e *Evaluator) prepared(view snapshot, flag model.Flag) (p fe.PreparedFlag, known bool, err error) {
	fp := fingerprintOf(view.View, flag)
	if p, ok := e.memo.get(fp); ok {
		return p, false, nil
	}
	if err, ok := e.memo.failure(fp); ok {
		return fe.PreparedFlag{}, true, err
	}
	config, err := flagConfig(flag)
	if err != nil {
		e.memo.putFailure(fp, err, view.gen)
		return fe.PreparedFlag{}, false, err
	}
	flags, err := e.engine.PrepareFlags(string(config))
	if err != nil {
		// flagd-evaluator wraps the failures of its engine (a trap, no instance) and states a rejection of the
		// configuration as text: only the rejection belongs to the definition.
		if errors.Unwrap(err) == nil && !e.closed.Load() {
			e.memo.putFailure(fp, err, view.gen)
		}
		return fe.PreparedFlag{}, false, err
	}
	p, ok := flags[flag.Key]
	if !ok {
		return fe.PreparedFlag{}, false, fmt.Errorf("flagd-evaluator returned no prepared flag for %q", flag.Key)
	}
	return e.memo.put(fp, p, view.gen), false, nil
}

// fingerprintOf returns the fingerprint flagd's configuration format stored for the flag, or, for a flag without a
// flagd document, one computed here. No document lists a computed fingerprint, so every sweep drops those entries and
// such a flag is prepared again on its next use; flags reach the store through flagd's format, which always writes
// documents, so only a store filled otherwise has them.
func fingerprintOf(view store.View, flag model.Flag) string {
	set := store.FlagSetID(flag, nil)
	for _, d := range view.Documents(formatType, flag.Source) {
		if d.FlagSet != set {
			continue
		}
		if fingerprints, ok := d.Value.(map[string]string); ok {
			if fp, ok := fingerprints[flag.Key]; ok {
				return fp
			}
		}
		break
	}
	b, _ := json.Marshal(flag)
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00", set, flag.Source)
	h.Write(b)
	return "local:" + hex.EncodeToString(h.Sum(nil))
}

// flagDefinition is one flag of flagd's configuration format as flagd-evaluator reads it.
type flagDefinition struct {
	State          string          `json:"state"`
	DefaultVariant *string         `json:"defaultVariant"`
	Variants       map[string]any  `json:"variants"`
	Targeting      json.RawMessage `json:"targeting,omitempty"`
	Metadata       model.Metadata  `json:"metadata,omitempty"`
}

// flagConfig is a configuration of the one flag, under its key. The flag-set metadata stays out: the relay adds it
// to every result.
func flagConfig(flag model.Flag) ([]byte, error) {
	def := flagDefinition{
		State: flag.State, Variants: flag.Variants, Targeting: flag.Targeting, Metadata: flag.Metadata,
	}
	if flag.DefaultVariant != "" {
		def.DefaultVariant = &flag.DefaultVariant
	}
	if def.Variants == nil {
		def.Variants = map[string]any{}
	}
	return json.Marshal(map[string]map[string]flagDefinition{"flags": {flag.Key: def}})
}

// zeroOfDefault returns the zero value of the type of the flag's default variant, and whether that type is a
// bool, string, number or object.
func zeroOfDefault(flag model.Flag) (any, bool) {
	switch flag.Variants[flag.DefaultVariant].(type) {
	case bool:
		return false, true
	case string:
		return "", true
	case float64:
		return float64(0), true
	case map[string]any:
		return map[string]any(nil), true
	}
	return nil, false
}

// matchesDefaultType reports whether value has the type of the flag's default variant, the rule for bulk
// resolutions. Flags of any other type accept every non-null value.
func matchesDefaultType(flag model.Flag, value any) bool {
	switch flag.Variants[flag.DefaultVariant].(type) {
	case bool:
		_, ok := value.(bool)
		return ok
	case string:
		_, ok := value.(string)
		return ok
	case float64:
		_, ok := value.(float64)
		return ok
	case map[string]any:
		_, ok := value.(map[string]any)
		return ok
	}
	return value != nil
}
