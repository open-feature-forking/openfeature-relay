package eventcollector

import (
	"bytes"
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
		`{"kind": "evaluation", "flagKey": 5}`, `{"kind": "evaluation", "flagKey": "x", "variant": 1, "reason": 2}`, `{"kind": "evaluation", "flagKey": "x", "time": "yesterday"}`,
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
		// The reason is compared exactly. The one documented exception (#177, Q2 (a), pinned by
		// TestRandomChoiceBetweenTwoFaultsIsKept): of two or more wrong-typed string fields of an evaluation event,
		// which one is reported depends on map iteration.
		ev2, reason2 := parseEvent(json.RawMessage(raw), now)
		if (ev == nil) != (ev2 == nil) || !reflect.DeepEqual(ev, ev2) || (reason != reason2 && wrongStringFields(raw) < 2) {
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

// wrongStringFields counts the string fields of an evaluation event that hold something other than a string or null.
func wrongStringFields(raw []byte) int {
	var item map[string]any
	// Decode like parseEvent does: it reads the first JSON value and ignores bytes after it, which Unmarshal rejects.
	if json.NewDecoder(bytes.NewReader(raw)).Decode(&item) != nil {
		return 0
	}
	n := 0
	for _, name := range []string{"flagKey", "flagSet", "format", "variant", "reason", "errorCode", "targetingKey"} {
		if v, ok := item[name]; ok && v != nil {
			if _, isString := v.(string); !isString {
				n++
			}
		}
	}
	return n
}
