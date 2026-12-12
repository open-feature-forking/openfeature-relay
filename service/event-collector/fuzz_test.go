package eventcollector

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/events"
)

func FuzzParseEvent(f *testing.F) {
	for _, s := range []string{
		`{"kind": "evaluation", "time": "2026-01-02T03:04:05Z", "flagKey": "checkout", "flagSet": "web", "format": "flagd", "variant": "on", "reason": "TARGETING_MATCH", "targetingKey": "user-1", "value": true, "origin": "service"}`,
		`{"kind": "evaluation", "flagKey": "banner", "errorCode": "FLAG_NOT_FOUND", "reason": "ERROR"}`,
		`{"kind": "tracking", "time": "2026-01-02T03:04:06Z", "name": "purchase", "targetingKey": "user-1", "value": 9.5, "details": {"currency": "EUR"}}`,
		`{"kind": "evaluation"}`, `{"kind": "tracking"}`, `{"kind": "metric", "flagKey": "x"}`, `{"flagKey": "x"}`,
		`{"kind": "evaluation", "flagKey": 5}`, `{"kind": "evaluation", "flagKey": "x", "time": "yesterday"}`,
		`{"kind": "evaluation", "flagKey": "x", "value": {"a": [1, 2, {"b": 1e999}]}}`,
		`{"kind": "tracking", "name": "n", "value": 1e999}`, `{"kind": "evaluation", "flagKey": "x", "hasValue": 1}`,
		`null`, `[]`, `"s"`, `5`, `{`, ``,
	} {
		f.Add([]byte(s))
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	f.Fuzz(func(t *testing.T, raw []byte) {
		ev, reason := parseEvent(json.RawMessage(raw), now)
		if (ev == nil) == (reason == "") {
			t.Fatalf("exactly one of event and reason is set: %v / %q", ev, reason)
		}
		// which of two wrong fields is reported is left to map iteration, so only the verdict and an accepted event are compared
		ev2, reason2 := parseEvent(json.RawMessage(raw), now)
		if (ev == nil) != (ev2 == nil) || !reflect.DeepEqual(ev, ev2) || (ev == nil && reason == "") != (ev2 == nil && reason2 == "") {
			t.Fatalf("parseEvent is not deterministic for %q: %v / %v", raw, ev, ev2)
		}
		switch e := ev.(type) {
		case events.Evaluation:
			if e.FlagKey == "" || e.Origin != events.OriginInProcess {
				t.Fatalf("accepted evaluation event %+v", e)
			}
		case events.Tracking:
			if e.EventName == "" || e.Origin != events.OriginInProcess {
				t.Fatalf("accepted tracking event %+v", e)
			}
		}
		if ev != nil {
			// an accepted event can be encoded for a sink
			if _, err := json.Marshal(ev); err != nil {
				t.Fatalf("accepted event does not marshal: %v", err)
			}
		}
	})
}
