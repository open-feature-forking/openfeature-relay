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
// well, under the configuration metadata too, which reads no allFlags.json. The Gherkin scenarios "Flag set metadata
// change" rely on it.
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
	golden(t, "selector-metadata-change-flags.after-one-change.json", copied("selector-metadata-change-flags.json"))
	require.Eventually(t, func() bool {
		value, code := b.resolveString(nil, "metadata-change-modified-flag")
		return code == 200 && value == "bar"
	}, 5*time.Second, 100*time.Millisecond, "flagd serves the toggled flag")

	change = b.call(http.MethodGet, "/change")
	require.Equal(t, 200, change.code, change.body)
	golden(t, "selector-metadata-change-flags.after-two-changes.json", copied("selector-metadata-change-flags.json"))

	require.Equal(t, ok("flagd started successfully"), b.call(http.MethodGet, "/start?config=default").body)
}
