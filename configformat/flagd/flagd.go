// Package flagd is flagd's configuration format: the JSON flag configuration with its schema,
// `$evaluators` references, flag sets and default variants. It imports no evaluator.
package flagd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	schema "github.com/open-feature/flagd-schemas/json"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// Type is the name of flagd's configuration format.
const Type = configformat.DefaultType

// maxSafeInteger is 2^53-1, the largest integer exactly representable as a float64
const maxSafeInteger = 1<<53 - 1

// Definition is a validated flag configuration.
type Definition struct {
	Flags    []model.Flag
	Metadata map[string]any
}

type evaluators struct {
	Evaluators map[string]json.RawMessage `json:"$evaluators"`
}

// Validator checks flag configurations without touching a store.
type Validator struct {
	logger *logger.Logger
	schema *jsonschema.Schema

	mu sync.Mutex
	// last holds, under --debug only, what each source and selector delivered last. It is never pruned: it holds one
	// entry per source and selector the configuration names, and sources are fixed for the life of the process.
	last map[deliveryKey]delivered
}

type deliveryKey struct{ source, selector string }

// delivered is the digest of a document and the count of the store's clears when it was delivered.
type delivered struct {
	sum    [sha256.Size]byte
	clears uint64
}

// NewValidator compiles flagd's JSON schema. Violations of the schema are logged as warnings and do
// not reject a configuration.
func NewValidator(log *logger.Logger) *Validator {
	compiler := jsonschema.NewCompiler()
	for url, data := range map[string]string{
		"https://flagd.dev/schema/v0/flagd.json":     schema.FlagdSchema,
		"https://flagd.dev/schema/v0/flags.json":     schema.FlagSchema,
		"https://flagd.dev/schema/v0/targeting.json": schema.TargetingSchema,
	} {
		if err := addSchemaResource(compiler, url, data); err != nil {
			log.Warn("Failed to add schema resource", zap.Error(err))
		}
	}
	compiled, err := compiler.Compile("https://flagd.dev/schema/v0/flagd.json")
	if err != nil {
		log.Fatal("Failed to compile schema", zap.Error(err))
	}
	return &Validator{logger: log, schema: compiled}
}

func addSchemaResource(compiler *jsonschema.Compiler, url string, schemaData string) error {
	unmarshalJSON, err := jsonschema.UnmarshalJSON(strings.NewReader(schemaData))
	if err != nil {
		return err
	}
	return compiler.AddResource(url, unmarshalJSON)
}

// Validate parses a flag configuration and rejects it for: unparsable JSON, a broken `$evaluators`,
// metadata that is not an object, unparsable `flags`, or a default variant that is not one of the
// flag's variants. Flags are checked in key order for map form and in array order for array form.
// A rejection carries the text of the underlying error as its reason.
func (v *Validator) Validate(in configformat.Input) (Definition, error) {
	return v.validate(in, 0)
}

// validate is Validate for a store that Clear emptied clears times.
func (v *Validator) validate(in configformat.Input, clears uint64) (Definition, error) {
	var definition Definition

	inst, err := jsonschema.UnmarshalJSON(strings.NewReader(in.Data))
	if err != nil {
		return definition, reject(in.Source, "document", fmt.Errorf("failed to unmarshal JSON string: %v", err))
	}
	repeated := v.repeated(in, clears)
	if err := v.schema.Validate(inst); err != nil && !repeated {
		v.logger.Warn(fmt.Sprintf(
			"flag definition does not conform to the schema; validation errors: %s", err),
		)
	}

	type jsonRawDef struct {
		Flags    json.RawMessage `json:"flags"`
		Metadata map[string]any  `json:"metadata"`
	}

	// Transpose evaluators and unmarshal directly into the definition
	transposedConfig, err := v.transposeEvaluators(in.Data)
	if err != nil {
		return definition, reject(in.Source, "$evaluators", fmt.Errorf("transposing evaluators: %w", err))
	}

	var rawDef jsonRawDef
	if err := json.Unmarshal([]byte(transposedConfig), &rawDef); err != nil {
		return definition, reject(in.Source, "metadata", fmt.Errorf("unmarshalling provided configurations: %w", err))
	}
	definition.Metadata = rawDef.Metadata
	definition.Flags = []model.Flag{}

	// Check if flags is an array or object
	trimmed := strings.TrimSpace(string(rawDef.Flags))
	if strings.HasPrefix(trimmed, "[") {
		var flags []model.Flag
		if err := json.Unmarshal(rawDef.Flags, &flags); err != nil {
			return definition, reject(in.Source, "flags", fmt.Errorf("unmarshalling flags array: %w", err))
		}
		if flags != nil {
			definition.Flags = flags
		}
	} else {
		var flagsMap map[string]model.Flag
		if err := json.Unmarshal(rawDef.Flags, &flagsMap); err != nil {
			return definition, reject(in.Source, "flags", fmt.Errorf("unmarshalling flags map: %w", err))
		}
		for _, k := range sortedKeys(flagsMap) {
			f := flagsMap[k]
			f.Key = k
			definition.Flags = append(definition.Flags, f)
		}
	}
	v.warnUnsafeNumericVariants(definition)
	if err := validateDefaultVariants(definition); err != nil {
		return definition, reject(in.Source, defaultVariantFlag(definition), err)
	}
	return definition, nil
}

func reject(source, entry string, err error) error {
	return configformat.Rejection{Source: source, Entry: entry, Reason: err.Error()}
}

// repeated reports whether the source delivers, under --debug, the document it delivered last, into a store that has
// not been emptied since. Every evaluation logs under --debug and waits on the log sink while the schema warning is
// written, which for a large document is hundreds of kilobytes; a stream recycled every few seconds would hold
// evaluations on a throttled sink (#431). Without --debug the warning is logged on every delivery, as released flagd
// does; after Reset, which empties the store and reloads every source, it is logged again as at the start.
func (v *Validator) repeated(in configformat.Input, clears uint64) bool {
	if !v.logger.Logger.Core().Enabled(zapcore.DebugLevel) {
		return false
	}
	key := deliveryKey{source: in.Source, selector: in.Selector}
	now := delivered{sum: sha256.Sum256([]byte(in.Data)), clears: clears}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.last == nil {
		v.last = map[deliveryKey]delivered{}
	}
	prev, seen := v.last[key]
	v.last[key] = now
	return seen && prev == now
}

// warnUnsafeNumericVariants warns about numeric variants outside the safe range
func (v *Validator) warnUnsafeNumericVariants(definition Definition) {
	for _, flag := range definition.Flags {
		for name, variant := range flag.Variants {
			if f, ok := variant.(float64); ok && math.Abs(f) > maxSafeInteger {
				// TODO(#2101): update message
				v.logger.Warn(fmt.Sprintf(
					"variant '%s' of flag '%s' is outside [-(2^53-1), 2^53-1]; it may be inaccurate "+
						"and is rejected in strict numeric range mode (the default in future versions)", name, flag.Key))
			}
		}
	}
}

// validateDefaultVariants returns an error if any of the default variants aren't valid
func validateDefaultVariants(definition Definition) error {
	for _, flag := range definition.Flags {
		// Default Variant is not provided in the config
		if flag.DefaultVariant == "" {
			continue
		}

		if _, ok := flag.Variants[flag.DefaultVariant]; !ok {
			return fmt.Errorf(
				"default variant: '%s' isn't a valid variant of flag: '%s'", flag.DefaultVariant, flag.Key,
			)
		}
	}

	return nil
}

// defaultVariantFlag names the first flag whose default variant is not one of its variants.
func defaultVariantFlag(definition Definition) string {
	for _, flag := range definition.Flags {
		if flag.DefaultVariant == "" {
			continue
		}
		if _, ok := flag.Variants[flag.DefaultVariant]; !ok {
			return flag.Key
		}
	}
	return ""
}

// maxExpandedBytes bounds the size of the references' expansion in a document. A reference expands to a
// copy of its evaluator, so a chain of evaluators that each refer to the previous one twice doubles the
// document at every level.
const maxExpandedBytes = 64 << 20

// transposeEvaluators replaces every `{"$ref":"<name>"}` object of the document with the evaluator of that
// name, which may itself contain references. The result does not depend on the order of the evaluators.
// A reference stays in place, as in flagd, when it names no evaluator, and when its evaluator is part of a
// cycle of references or the reference is inside one: flagd leaves such a reference unresolved in the
// flags that use it, which fail at evaluation. Each is logged once. An expansion above maxExpandedBytes
// is an error.
func (v *Validator) transposeEvaluators(state string) (string, error) {
	var ev evaluators
	if err := json.Unmarshal([]byte(state), &ev); err != nil {
		return "", fmt.Errorf("unmarshal: %w", err)
	}

	// round-trip to normalize whitespace
	var raw map[string]any
	if err := json.Unmarshal([]byte(state), &raw); err != nil {
		return "", fmt.Errorf("normalize: %w", err)
	}

	names := sortedKeys(ev.Evaluators)
	trees := make(map[string]any, len(names))
	for _, name := range names {
		if len(ev.Evaluators[name]) < 3 {
			return "", errors.New("evaluator object is empty")
		}
		dec := json.NewDecoder(strings.NewReader(string(ev.Evaluators[name])))
		dec.UseNumber()
		var tree any
		if err := dec.Decode(&tree); err != nil {
			return "", fmt.Errorf("evaluator '%s': %w", name, err)
		}
		trees[name] = tree
	}

	r := &refResolver{raw: ev.Evaluators, trees: trees, done: map[string]resolved{}, missing: map[string]bool{}}
	r.findCycles(names)

	out := make(map[string]any, len(raw))
	for _, k := range sortedKeys(raw) {
		if k == "$evaluators" {
			out[k] = raw[k]
			continue
		}
		res, err := r.walk(raw[k], false)
		if err != nil {
			return "", err
		}
		out[k] = res.value
	}
	for _, cycle := range r.cycles {
		v.logger.Warn(fmt.Sprintf("$ref cycle %s in $evaluators: the references of the cycle are left unresolved", cycle))
	}
	for _, name := range sortedKeys(r.missing) {
		v.logger.Warn(fmt.Sprintf("$ref '%s' names no evaluator in $evaluators and is left unresolved", name))
	}

	normalized, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("normalize marshal: %w", err)
	}
	return string(normalized), nil
}

type resolved struct {
	value any
	size  int64 // bytes of value once marshalled
	refs  bool  // whether value holds a resolved reference
}

type refResolver struct {
	raw     map[string]json.RawMessage
	trees   map[string]any
	done    map[string]resolved
	cyclic  map[string]bool // evaluators that can reach themselves through references
	cycles  []string        // one description per strongly connected set of evaluators
	missing map[string]bool
	total   int64
}

// findCycles marks the evaluators on a cycle of references. A reference to one of them is never resolved,
// which makes the result independent of the order the evaluators are visited in.
func (r *refResolver) findCycles(names []string) {
	edges := make(map[string][]string, len(names))
	for _, name := range names {
		set := map[string]bool{}
		collectRefs(r.trees[name], r.raw, set)
		edges[name] = sortedKeys(set)
	}

	// Tarjan's strongly connected components
	index, low := map[string]int{}, map[string]int{}
	onStack := map[string]bool{}
	var stack []string
	next := 0
	r.cyclic = map[string]bool{}
	var connect func(n string)
	connect = func(n string) {
		index[n], low[n] = next, next
		next++
		stack = append(stack, n)
		onStack[n] = true
		for _, m := range edges[n] {
			if _, seen := index[m]; !seen {
				connect(m)
				low[n] = min(low[n], low[m])
			} else if onStack[m] {
				low[n] = min(low[n], index[m])
			}
		}
		if low[n] != index[n] {
			return
		}
		var members []string
		for {
			m := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			onStack[m] = false
			members = append(members, m)
			if m == n {
				break
			}
		}
		if len(members) == 1 && !slices.Contains(edges[n], n) {
			return
		}
		slices.Sort(members)
		for _, m := range members {
			r.cyclic[m] = true
		}
		r.cycles = append(r.cycles, describeCycle(members, edges))
	}
	for _, name := range names {
		if _, seen := index[name]; !seen {
			connect(name)
		}
	}
	slices.Sort(r.cycles)
}

// describeCycle names a shortest cycle through the smallest member of a strongly connected set, in a
// fixed order: "a -> b -> a".
func describeCycle(members []string, edges map[string][]string) string {
	start := members[0]
	in := map[string]bool{}
	for _, m := range members {
		in[m] = true
	}
	prev := map[string]string{}
	queue := []string{start}
	for len(queue) > 0 {
		n := queue[0]
		queue = queue[1:]
		for _, m := range edges[n] {
			if !in[m] {
				continue
			}
			if m == start {
				path := []string{start}
				for c := n; c != start; c = prev[c] {
					path = append(path, c)
				}
				slices.Reverse(path[1:])
				return strings.Join(append(path, start), " -> ")
			}
			if _, seen := prev[m]; !seen {
				prev[m] = n
				queue = append(queue, m)
			}
		}
	}
	return start
}

// collectRefs adds the names of the evaluators that node refers to.
func collectRefs(node any, evaluators map[string]json.RawMessage, into map[string]bool) {
	switch n := node.(type) {
	case map[string]any:
		if ref, ok := n["$ref"].(string); ok && len(n) == 1 {
			if _, exists := evaluators[ref]; exists {
				into[ref] = true
			}
			return
		}
		for _, c := range n {
			collectRefs(c, evaluators, into)
		}
	case []any:
		for _, c := range n {
			collectRefs(c, evaluators, into)
		}
	}
}

// evaluator resolves the evaluator name once. The references of an evaluator are never circular here:
// those of a cycle are left unresolved. An evaluator without a resolved reference is inserted as written;
// it is compacted when the document is marshalled.
func (r *refResolver) evaluator(name string) (resolved, error) {
	if res, ok := r.done[name]; ok {
		return res, nil
	}
	res, err := r.walk(r.trees[name], true)
	if err != nil {
		return resolved{}, err
	}
	if !res.refs {
		res = resolved{value: r.raw[name], size: leafSize(r.raw[name])}
	}
	// A size above the bound is rejected when it is inserted; capping it keeps the size of a deep fan-out
	// from overflowing.
	res.size = min(res.size, maxExpandedBytes+1)
	r.done[name] = res
	return res, nil
}

// leafSize is the size of a scalar as json.Marshal writes it, escapes included.
func leafSize(v any) int64 {
	b, err := json.Marshal(v)
	if err != nil {
		return int64(len(fmt.Sprint(v)))
	}
	return int64(len(b))
}

// walk resolves the references under node. Only an evaluator's size counts towards maxExpandedBytes, so sizes are
// computed only when sized is set: inside an evaluator. A node is copied only when a reference under it resolves;
// otherwise it is returned as it is.
func (r *refResolver) walk(node any, sized bool) (resolved, error) {
	switch n := node.(type) {
	case map[string]any:
		if ref, ok := n["$ref"].(string); ok && len(n) == 1 {
			if _, exists := r.raw[ref]; !exists {
				r.missing[ref] = true
				return unresolved(n, sized), nil
			}
			if r.cyclic[ref] {
				return unresolved(n, sized), nil
			}
			res, err := r.evaluator(ref)
			if err != nil {
				return resolved{}, err
			}
			// Inside an evaluator the insertion is part of that evaluator's size, which counts when the
			// evaluator is inserted into the document.
			if !sized {
				r.total += res.size
			}
			if r.total > maxExpandedBytes {
				return resolved{}, fmt.Errorf("$evaluators expand to a document that is too large (limit %d bytes)", maxExpandedBytes)
			}
			res.refs = true
			return res, nil
		}
		out := resolved{value: n, size: 2}
		var values map[string]any
		for k, c := range n {
			res, err := r.walk(c, sized)
			if err != nil {
				return resolved{}, err
			}
			if sized {
				out.size += leafSize(k) + 1 + res.size + 1
			}
			if res.refs {
				if values == nil {
					values = maps.Clone(n)
					out.value, out.refs = values, true
				}
				values[k] = res.value
			}
		}
		return out, nil
	case []any:
		out := resolved{value: n, size: 2}
		var values []any
		for i, c := range n {
			res, err := r.walk(c, sized)
			if err != nil {
				return resolved{}, err
			}
			if sized {
				out.size += res.size + 1
			}
			if res.refs {
				if values == nil {
					values = slices.Clone(n)
					out.value, out.refs = values, true
				}
				values[i] = res.value
			}
		}
		return out, nil
	default:
		return unresolved(n, sized), nil
	}
}

// unresolved is a node that stays as it is.
func unresolved(n any, sized bool) resolved {
	if !sized {
		return resolved{value: n}
	}
	return resolved{value: n, size: leafSize(n)}
}

// Format is flagd's configuration format on a store.
type Format struct {
	*Validator
	store *store.Store
}

// NewFormat creates flagd's configuration format on st.
func NewFormat(st *store.Store, log *logger.Logger) *Format {
	return NewValidator(log).On(st)
}

// On creates flagd's configuration format on st, sharing the compiled schema.
func (v *Validator) On(st *store.Store) *Format {
	return &Format{Validator: v, store: st}
}

var _ configformat.ConfigurationFormat = (*Format)(nil)

// Type implements configformat.ConfigurationFormat.
func (*Format) Type() string { return Type }

// Accept validates the delivery and applies its flags and one document per flag set. A document's
// version is a SHA-256 over the sorted fingerprints of its flags.
func (f *Format) Accept(_ context.Context, in configformat.Input) (configformat.Result, error) {
	definition, err := f.validate(in, f.store.Clears())
	if err != nil {
		return configformat.Result{}, err
	}

	bySet := map[string][]model.Flag{}
	// a flag set named only by the set's metadata still gets a document; the unnamed flag set does not,
	// because a delivery replaces the unnamed flag set only through the flags it contains
	if id, ok := definition.Metadata["flagSetId"].(string); ok && id != "" {
		bySet[id] = nil
	}
	for _, flag := range definition.Flags {
		id := store.FlagSetID(flag, definition.Metadata)
		bySet[id] = append(bySet[id], flag)
	}

	previous := map[string]map[string]string{}
	for _, d := range f.store.Documents(Type, in.Source) {
		if fingerprints, ok := d.Value.(map[string]string); ok {
			previous[d.FlagSet] = fingerprints
		}
	}

	var result configformat.Result
	var documents []store.Document
	for _, set := range sortedKeys(bySet) {
		fingerprints := make(map[string]string, len(bySet[set]))
		for _, flag := range bySet[set] {
			fingerprints[flag.Key] = fingerprint(flag, definition.Metadata)
		}
		report := configformat.DocumentReport{FlagSet: set, FlagKeys: sortedKeys(fingerprints)}
		h := sha256.New()
		fmt.Fprintf(h, "metadata=%s;", marshal(definition.Metadata))
		for _, key := range report.FlagKeys {
			fmt.Fprintf(h, "%s=%s;", key, fingerprints[key])
			if old, ok := previous[set][key]; !ok {
				report.Added = append(report.Added, key)
			} else if old != fingerprints[key] {
				report.Updated = append(report.Updated, key)
			}
		}
		for _, key := range sortedKeys(previous[set]) {
			if _, ok := fingerprints[key]; !ok {
				report.Removed = append(report.Removed, key)
			}
		}
		report.Version = hex.EncodeToString(h.Sum(nil))

		result.Documents = append(result.Documents, report)
		documents = append(documents, store.Document{
			Format: Type, Source: in.Source, FlagSet: set, Version: report.Version,
			FlagKeys: slices.Clone(report.FlagKeys), Value: fingerprints,
		})
	}

	err = f.store.Apply(store.ApplyRequest{
		Format: Type, Source: in.Source, Flags: definition.Flags, SetMetadata: definition.Metadata,
		Documents: documents, Incremental: in.IncrementalUpdate,
	})
	if err != nil {
		return configformat.Result{}, err
	}
	return result, nil
}

// fingerprint covers the flag as the store keeps it, with the set's metadata merged in.
func fingerprint(flag model.Flag, setMetadata model.Metadata) string {
	if setMetadata != nil || flag.Metadata != nil {
		merged := make(model.Metadata, len(setMetadata)+len(flag.Metadata))
		maps.Copy(merged, setMetadata)
		maps.Copy(merged, flag.Metadata)
		flag.Metadata = merged
	}
	sum := sha256.Sum256([]byte(strconv.Quote(flag.Key) + marshal(flag)))
	return hex.EncodeToString(sum[:])
}

func marshal(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		// values that were just unmarshalled from JSON marshal back
		panic(fmt.Sprintf("unable to marshal %T: %v", v, err))
	}
	return string(b)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Factory creates flagd's configuration format.
type Factory struct{}

var _ configformat.Factory = Factory{}

// Type implements configformat.Factory.
func (Factory) Type() string { return Type }

// Create implements configformat.Factory.
func (Factory) Create(s configformat.Settings) (configformat.ConfigurationFormat, error) {
	if s.Store == nil || s.Logger == nil {
		return nil, errors.New("flagd's configuration format needs a store and a logger")
	}
	return NewFormat(s.Store, s.Logger), nil
}

// NewFactory returns the factory of flagd's configuration format, as a generated main of a distribution calls it.
func NewFactory() configformat.Factory { return Factory{} }
