package secret

import (
	"strconv"
	gosync "sync"
)

var sourceNames struct {
	mu    gosync.RWMutex
	names map[string]string
}

// RegisterSources derives the display name of every source of a configuration, once, in configuration order. A name is
// RedactURI of the URI; when two sources redact to the same text (they differ only in credentials or query), each gets
// " (source N)" with N its 1-based position, never a part of a credential.
//
// The raw URI of a source is its key: the fetcher uses it, the store, the readiness, the events and the selectors a
// client sends. It is never shown. What leaves the process or is written (a log line, an error, a metric label, a
// span, an event payload sent on) shows SourceName.
func RegisterSources(uris []string) {
	redacted := make(map[string][]int, len(uris))
	for i, uri := range uris {
		shown := RedactURI(uri)
		redacted[shown] = append(redacted[shown], i)
	}
	names := make(map[string]string, len(uris))
	for shown, at := range redacted {
		for _, i := range at {
			if len(at) == 1 {
				names[uris[i]] = shown
			} else {
				names[uris[i]] = shown + " (source " + strconv.Itoa(i+1) + ")"
			}
		}
	}
	sourceNames.mu.Lock()
	defer sourceNames.mu.Unlock()
	if sourceNames.names == nil {
		sourceNames.names = map[string]string{}
	}
	for uri, name := range names {
		sourceNames.names[uri] = name
	}
}

// SourceName is the name that may be shown for a source: the one RegisterSources derived, else RedactURI.
func SourceName(uri string) string {
	sourceNames.mu.RLock()
	name, ok := sourceNames.names[uri]
	sourceNames.mu.RUnlock()
	if ok {
		return name
	}
	return RedactURI(uri)
}
