// Package router implements evaluator.Evaluator over several evaluators, one per configuration format. It
// finds the evaluator that owns a flag from the documents the formats stored and hands it the request.
package router

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/model"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
)

// Route sends the flags of one configuration format to an evaluator.
type Route struct {
	Format    string
	Evaluator evaluator.Evaluator
}

// Router is an evaluator.Evaluator over the routes it was built with.
type Router struct {
	store  *store.Store
	routes []Route
}

var _ evaluator.Evaluator = (*Router)(nil)

// New returns a router over routes. A router with one route hands every request to it and needs no store;
// otherwise the store holds the documents that decide where a flag goes. Each format has one route.
// Close closes the evaluator of every route, so an evaluator in two routes is closed twice.
func New(st *store.Store, routes ...Route) (*Router, error) {
	if len(routes) == 0 {
		return nil, errors.New("a router needs at least one evaluator")
	}
	seen := make(map[string]struct{}, len(routes))
	for _, route := range routes {
		if route.Evaluator == nil || route.Format == "" {
			return nil, errors.New("a route needs a configuration format and an evaluator")
		}
		if _, dup := seen[route.Format]; dup {
			return nil, fmt.Errorf("two evaluators for the configuration format %q", route.Format)
		}
		seen[route.Format] = struct{}{}
	}
	if len(routes) > 1 && st == nil {
		return nil, errors.New("a router over several evaluators needs a store")
	}
	return &Router{store: st, routes: routes}, nil
}

// entry is a flag a document holds.
type entry struct {
	flagSet  string
	key      string
	priority int
	route    int
}

// Evaluate implements evaluator.Evaluator.
//
// With one evaluator the request goes to it unchanged. Otherwise the router reads the documents the selector
// names through one view and, for each (flag set, key), picks the evaluator of the document from the
// highest-priority source. A bulk request gets one result for each pick; a single key goes to the evaluator of
// the highest-priority source, which decides between the flag sets of that source as it does without a router.
// A key no document holds is FLAG_NOT_FOUND. The metadata returned is the selector's, extended by what the
// evaluators return.
//
// The router routes from its own view and each evaluator then reads its own, so a request across several
// formats is not one snapshot: a delivery between the two reads can move a key. Consistency (BR-011) holds
// for each evaluator.
func (r *Router) Evaluate(ctx context.Context, req evaluator.Request, dst []evaluator.Result) ([]evaluator.Result, model.Metadata, error) {
	if len(r.routes) == 1 {
		return r.evaluate(ctx, r.routes[0], req, dst)
	}

	view := r.store.View()
	wanted := req.WantedKeys()
	entries := r.collect(view, req.Selector, wanted)
	meta := req.Selector.ToMetadata()

	if !req.Bulk && req.FlagKeys == nil {
		return r.single(ctx, req, entries, dst, meta)
	}

	return r.bulk(ctx, req, entries, dst, meta)
}

// pair identifies a flag within a flag set.
type pair struct{ flagSet, key string }

// bulk answers a bulk request or an explicit key list, one result for each winning (flag set, key).
func (r *Router) bulk(
	ctx context.Context, req evaluator.Request, entries []entry, dst []evaluator.Result, meta model.Metadata,
) ([]evaluator.Result, model.Metadata, error) {
	winners := winnersOf(entries)
	keysOf := r.keysPerRoute(winners)
	results, merged := r.evaluateRoutes(ctx, req, winners, keysOf, meta)
	results = fillNotFound(req, results, meta)
	sortResults(req, results)
	return append(dst, results...), merged, nil
}

// winnersOf picks, for each (flag set, key), the entry of the highest-priority source.
func winnersOf(entries []entry) map[pair]entry {
	winners := map[pair]entry{}
	for _, e := range entries {
		p := pair{e.flagSet, e.key}
		if best, ok := winners[p]; !ok || e.priority > best.priority {
			winners[p] = e
		}
	}
	return winners
}

// keysPerRoute lists the keys each route wins, indexed like the routes.
func (r *Router) keysPerRoute(winners map[pair]entry) [][]string {
	keysOf := make([][]string, len(r.routes))
	seen := make([]map[string]struct{}, len(r.routes))
	for p, e := range winners {
		if seen[e.route] == nil {
			seen[e.route] = map[string]struct{}{}
		}
		if _, ok := seen[e.route][p.key]; !ok {
			seen[e.route][p.key] = struct{}{}
			keysOf[e.route] = append(keysOf[e.route], p.key)
		}
	}
	return keysOf
}

// evaluateRoutes sends each route the keys it won and merges what the evaluators return. The metadata is
// meta extended by the routes'; a route that fails answers GENERAL for each of its keys.
func (r *Router) evaluateRoutes(
	ctx context.Context, req evaluator.Request, winners map[pair]entry, keysOf [][]string, meta model.Metadata,
) ([]evaluator.Result, model.Metadata) {
	var results []evaluator.Result
	merged := model.Metadata{}
	for k, v := range meta {
		merged[k] = v
	}
	for i, route := range r.routes {
		if len(keysOf[i]) == 0 {
			continue
		}
		sort.Strings(keysOf[i])
		sub := req
		sub.FlagKeys, sub.FlagKey = keysOf[i], ""
		out, routeMeta, err := route.Evaluator.Evaluate(ctx, sub, nil)
		if err != nil {
			results = routeFailed(results, route, keysOf[i], meta)
			continue
		}
		for k, v := range routeMeta {
			if _, ok := merged[k]; !ok {
				merged[k] = v
			}
		}
		for _, res := range out {
			// an evaluator answers for every flag set holding a key, including those another format won
			if w, ok := winners[pair{res.FlagSet, res.FlagKey}]; ok && w.route != i {
				continue
			}
			res.Format = route.Format
			results = append(results, res)
		}
	}
	return results, merged
}

// routeFailed appends a GENERAL error result for each key of a route whose evaluator failed.
func routeFailed(results []evaluator.Result, route Route, keys []string, meta model.Metadata) []evaluator.Result {
	for _, key := range keys {
		results = append(results, evaluator.Result{
			FlagKey: key, Reason: model.ErrorReason, ErrorCode: model.GeneralErrorCode, Format: route.Format,
			ErrorMessage: model.GetErrorMessage(model.GeneralErrorCode), Metadata: meta,
		})
	}
	return results
}

// fillNotFound adds FLAG_NOT_FOUND for each key of an explicit list that has no result.
func fillNotFound(req evaluator.Request, results []evaluator.Result, meta model.Metadata) []evaluator.Result {
	if req.FlagKeys != nil && !req.Bulk {
		// an explicit list answers for every key it names
		has := make(map[string]struct{}, len(results))
		for _, res := range results {
			has[res.FlagKey] = struct{}{}
		}
		for _, key := range req.FlagKeys {
			if _, ok := has[key]; !ok {
				results = append(results, notFound(key, meta))
				has[key] = struct{}{}
			}
		}
	}
	return results
}

// sortResults orders a bulk request by (flag set, key) and an explicit list by the request's order.
func sortResults(req evaluator.Request, results []evaluator.Result) {
	var position map[string]int
	if !req.Bulk {
		// the first position of a key, as slices.Index finds it
		position = make(map[string]int, len(req.FlagKeys))
		for i := len(req.FlagKeys) - 1; i >= 0; i-- {
			position[req.FlagKeys[i]] = i
		}
	}
	sort.SliceStable(results, func(a, b int) bool {
		if !req.Bulk {
			return indexOf(position, results[a].FlagKey) < indexOf(position, results[b].FlagKey)
		}
		if results[a].FlagSet != results[b].FlagSet {
			return results[a].FlagSet < results[b].FlagSet
		}
		return results[a].FlagKey < results[b].FlagKey
	})
}

func (r *Router) single(
	ctx context.Context, req evaluator.Request, entries []entry, dst []evaluator.Result, meta model.Metadata,
) ([]evaluator.Result, model.Metadata, error) {
	best := -1
	for i, e := range entries {
		if best == -1 || e.priority > entries[best].priority {
			best = i
		}
	}
	if best == -1 {
		return append(dst, notFound(req.FlagKey, meta)), meta, nil
	}
	return r.evaluate(ctx, r.routes[entries[best].route], req, dst)
}

// evaluate hands the request to the route and stamps the results it appended with the route's format.
func (r *Router) evaluate(ctx context.Context, route Route, req evaluator.Request, dst []evaluator.Result) ([]evaluator.Result, model.Metadata, error) {
	from := len(dst)
	out, meta, err := route.Evaluator.Evaluate(ctx, req, dst)
	for i := from; i < len(out); i++ {
		out[i].Format = route.Format
	}
	return out, meta, err
}

// Evaluator returns the evaluator of a configuration format, for a caller that needs its native results.
func (r *Router) Evaluator(format string) (evaluator.Evaluator, bool) {
	for _, route := range r.routes {
		if route.Format == format {
			return route.Evaluator, true
		}
	}
	return nil, false
}

// collect lists the flags the documents of all routes hold, restricted by the selector and the wanted keys.
func (r *Router) collect(view store.View, selector store.Selector, wanted map[string]struct{}) []entry {
	flagSet, flagSetNamed := selector.DocumentFlagSet()
	onlySource := selector.Source()

	var entries []entry
	for priority, source := range r.store.Sources() {
		if onlySource != "" && source != onlySource {
			continue
		}
		for i, route := range r.routes {
			for _, doc := range view.Documents(route.Format, source) {
				if flagSetNamed && doc.FlagSet != flagSet {
					continue
				}
				entries = appendEntries(entries, doc, priority, i, wanted)
			}
		}
	}
	return entries
}

// appendEntries adds the flags of doc that the wanted keys allow; nil wanted allows every key.
func appendEntries(entries []entry, doc store.Document, priority, route int, wanted map[string]struct{}) []entry {
	for _, key := range doc.FlagKeys {
		if wanted != nil {
			if _, ok := wanted[key]; !ok {
				continue
			}
		}
		entries = append(entries, entry{flagSet: doc.FlagSet, key: key, priority: priority, route: route})
	}
	return entries
}

func notFound(key string, meta model.Metadata) evaluator.Result {
	return evaluator.Result{
		FlagKey: key, Reason: model.ErrorReason, ErrorCode: model.FlagNotFoundErrorCode,
		ErrorMessage: model.GetErrorMessage(model.FlagNotFoundErrorCode), Metadata: meta,
	}
}

// indexOf is slices.Index over the position map: -1 for a key the request did not name.
func indexOf(position map[string]int, key string) int {
	if i, ok := position[key]; ok {
		return i
	}
	return -1
}

// Close closes the evaluators of the routes that are an io.Closer, and returns their errors joined.
func (r *Router) Close() error {
	return closeEvaluators(r.routes)
}

// closeEvaluators closes the evaluators of routes that are an io.Closer, and returns their errors joined.
func closeEvaluators(routes []Route) error {
	var errs []error
	for _, route := range routes {
		if closer, ok := route.Evaluator.(io.Closer); ok {
			errs = append(errs, closer.Close())
		}
	}
	return errors.Join(errs...)
}
