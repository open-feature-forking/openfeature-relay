package testbed

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// selectorFiles are the selector files of the raw flags; the launchpad copies each to /flags as it is.
var selectorFiles = []string{
	"selector-flag-combined-metadata.json",
	"selector-flags.json",
	"selector-metadata-change-flags.json",
	"selector-resolve-metadata.json",
}

// testMetadataChange (C7): the selector files are copied to /flags, and /change toggles the metadata change file as
// well, under every configuration, metadata too, which reads no allFlags.json. /restart keeps the copies and the
// change; /reset (relay testbed only) restores them. The Gherkin scenarios "Flag set metadata change" rely on it.
func testMetadataChange(t *testing.T) {
	b := startBed(t)
	copied := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(b.flags, name))
		require.NoError(t, err, "%s is copied to /flags", name)
		return data
	}
	for _, name := range selectorFiles {
		// rawFile reads through docker exec, which trims the output
		require.Equal(t, b.rawFile("/rawflags/"+name), strings.TrimSpace(string(copied(name))), "%s is copied as it is", name)
	}

	require.Equal(t, ok("flagd started successfully"), b.call(http.MethodGet, "/start?config=metadata").body)
	value, code := b.resolveString(nil, "metadata-change-modified-flag")
	require.Equal(t, 200, code)
	require.Equal(t, "foo", value)

	change := b.call(http.MethodGet, "/change")
	require.Equal(t, 200, change.code, change.body)
	golden(t, "selector-metadata-change-flags.after-one-change.json", copied(metadataChangeFile))
	require.Eventually(t, func() bool {
		value, code := b.resolveString(nil, "metadata-change-modified-flag")
		return code == 200 && value == "bar"
	}, 5*time.Second, 100*time.Millisecond, "flagd serves the toggled flag")

	// /restart removes allFlags.json only, and keeps the change: the copy and flagd stay at the toggled file
	afterOne := copied(metadataChangeFile)
	require.Equal(t, 200, b.call(http.MethodGet, "/restart?seconds=2").code)
	_, err := b.allFlags()
	require.ErrorIs(t, err, os.ErrNotExist, "allFlags.json is gone during the restart")
	require.Equal(t, string(afterOne), string(copied(metadataChangeFile)), "the copies stay during the restart")
	b.waitReady(20 * time.Second)
	require.Equal(t, string(afterOne), string(copied(metadataChangeFile)), "the restart keeps the change")
	require.Eventually(t, func() bool {
		value, code := b.resolveString(nil, "metadata-change-modified-flag")
		return code == 200 && value == "bar"
	}, 5*time.Second, 100*time.Millisecond, "flagd still serves the toggled flag")

	change = b.call(http.MethodGet, "/change")
	require.Equal(t, 200, change.code, change.body)
	golden(t, "selector-metadata-change-flags.after-two-changes.json", copied(metadataChangeFile))

	// /reset restores the source file's bytes; the launchpad has no /reset (testOptionalOperations)
	if kind(t) == kindRelay {
		change = b.call(http.MethodGet, "/change")
		require.Equal(t, 200, change.code, change.body)
		reset := b.call(http.MethodPost, "/reset")
		require.Equal(t, 200, reset.code, reset.body)
		require.Equal(t, b.rawFile("/rawflags/"+metadataChangeFile), strings.TrimSpace(string(copied(metadataChangeFile))),
			"/reset restores the copy")
		value, code := b.resolveString(nil, "metadata-change-modified-flag")
		require.Equal(t, 200, code)
		require.Equal(t, "foo", value, "/reset restores what flagd serves")
	}

	// under the other configurations, which read allFlags.json, /change toggles the file as well
	for _, config := range []string{"ssl", "sync-payload", "default"} {
		require.Equal(t, ok("flagd started successfully"), b.call(http.MethodGet, "/start?config="+config).body, config)
		before := copied(metadataChangeFile)
		change := b.call(http.MethodGet, "/change")
		require.Equal(t, 200, change.code, "%s: %s", config, change.body)
		require.NotEqual(t, string(before), string(copied(metadataChangeFile)), "%s: /change toggles the file", config)
		for _, name := range selectorFiles {
			copied(name)
		}
	}
	require.Equal(t, ok("flagd started successfully"), b.call(http.MethodGet, "/start?config=default").body)
}

const metadataChangeFile = "selector-metadata-change-flags.json"
