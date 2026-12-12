package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// resolved is what flagd answers for a flag of the metadata change file.
type resolved struct {
	Variant  string         `json:"variant"`
	Metadata map[string]any `json:"metadata"`
}

// resolve resolves a string flag under the selector of the metadata change file.
func (b *bed) resolve(flag string) resolved {
	b.t.Helper()
	body := bytes.NewReader([]byte(fmt.Sprintf(`{"flagKey":%q,"context":{}}`, flag)))
	req, err := http.NewRequest(http.MethodPost,
		fmt.Sprintf("http://localhost:%d/flagd.evaluation.v1.Service/ResolveString", b.ports.rpc), body)
	require.NoError(b.t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Flagd-Selector", "rawflags/selector-metadata-change-flags.json")
	resp, err := b.client().Do(req)
	require.NoError(b.t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(b.t, err)
	require.Equal(b.t, 200, resp.StatusCode, string(data))
	var out resolved
	require.NoError(b.t, json.Unmarshal(data, &out))
	return out
}

// TestChangeUnderMetadataConfiguration: the configuration metadata reads no combined flags, so /change does not wait for
// them; it toggles the metadata change file, which flagd serves from the testbed source under the file's URI, and
// /start restores it.
func TestChangeUnderMetadataConfiguration(t *testing.T) {
	original, err := os.ReadFile("../../test-harness/flags/selector-metadata-change-flags.json")
	require.NoError(t, err)
	b := newBed(t, 10*time.Second, nil) // changes the working directory
	b.mustGet("/start?config=metadata")

	modified := b.resolve("metadata-change-modified-flag")
	require.Equal(t, "foo", modified.Variant)
	require.Equal(t, "10", modified.Metadata["version"])
	inheriting := b.resolve("metadata-change-inheriting-flag")
	require.Equal(t, "1", inheriting.Metadata["version"], "the flag set metadata")

	start := time.Now()
	b.mustGet("/change")
	require.Less(t, time.Since(start), 3*time.Second, "nothing waits for a source the configuration does not have")
	modified = b.resolve("metadata-change-modified-flag")
	require.Equal(t, "bar", modified.Variant)
	require.Equal(t, "11", modified.Metadata["version"])
	require.Equal(t, "2", b.resolve("metadata-change-inheriting-flag").Metadata["version"])
	require.Equal(t, "20", b.resolve("metadata-change-overriding-flag").Metadata["version"])
	rendered, err := os.ReadFile(filepath.Join(b.dir, "flags", "selector-metadata-change-flags.json"))
	require.NoError(t, err)
	require.Contains(t, string(rendered), `"version": "2"`)

	b.mustGet("/change")
	require.Equal(t, "foo", b.resolve("metadata-change-modified-flag").Variant, "a second change toggles back")

	b.mustGet("/change")
	b.mustGet("/start")
	require.Equal(t, "foo", b.resolve("metadata-change-modified-flag").Variant, "/start restores the baseline")
	require.Equal(t, "1", b.resolve("metadata-change-inheriting-flag").Metadata["version"])

	raw, err := os.ReadFile(filepath.Join(b.dir, "rawflags", "selector-metadata-change-flags.json"))
	require.NoError(t, err)
	require.Equal(t, original, raw, "no file of the raw flags is written")
}

// TestChangeUnderDefaultConfigurationTogglesTheMetadataChangeFile: the configuration default reads no selector file
// that /change toggles, yet the rendered copy changes, as the launchpad's does, and the changing flag still waits.
func TestChangeUnderDefaultConfigurationTogglesTheMetadataChangeFile(t *testing.T) {
	b := newBed(t, 10*time.Second, nil)
	b.mustGet("/change")
	b.requireVariant("bar")
	rendered, err := os.ReadFile(filepath.Join(b.dir, "flags", "selector-metadata-change-flags.json"))
	require.NoError(t, err)
	require.Contains(t, string(rendered), `"version": "2"`)
	for _, name := range []string{"selector-flags.json", "selector-flag-combined-metadata.json", "selector-resolve-metadata.json"} {
		_, err := os.Stat(filepath.Join(b.dir, "flags", name))
		require.NoError(t, err, "%s is copied to the flags directory", name)
	}
}
