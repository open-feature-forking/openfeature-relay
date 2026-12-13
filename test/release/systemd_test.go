package release

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// unitDirectives returns the [Service] directives of the unit file, one entry per line.
func unitDirectives(t *testing.T) map[string][]string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root(t), "systemd", "flagd.service"))
	require.NoError(t, err)
	got := map[string][]string{}
	section := ""
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "["):
			section = line
		case section == "[Service]":
			k, v, _ := strings.Cut(line, "=")
			got[k] = append(got[k], v)
		}
	}
	return got
}

// TestSystemdUnitIsSandboxed (#370 item 6, #78 "The systemd unit runs flagd as an unprivileged, sandboxed user"): the unit
// runs flagd as a dynamic user that cannot gain privileges, with the file system read-only apart from a private /tmp, and
// the flag configuration directory read-only.
func TestSystemdUnitIsSandboxed(t *testing.T) {
	d := unitDirectives(t)
	for k, want := range map[string]string{
		"DynamicUser":     "yes",
		"NoNewPrivileges": "yes",
		"ProtectSystem":   "strict",
		"ProtectHome":     "yes",
		"PrivateTmp":      "yes",
		"ReadOnlyPaths":   "/etc/flagd",
	} {
		require.Equal(t, []string{want}, d[k], k)
	}
	require.NotContains(t, d, "User", "the unit must not name a user: DynamicUser creates one")
	require.NotContains(t, d, "Group")
	// the configuration the unit reads is the one make install puts in place, with a mode the dynamic user can read
	require.Equal(t, []string{"/etc/flagd"}, d["WorkingDirectory"])
	require.Equal(t, []string{"flagd start --uri file:flags.json"}, d["ExecStart"])
}

// TestMakeInstallPutsTheUnitWhereTheDynamicUserReadsIt: the files make install writes are world-readable whatever the umask
// of root, and the directory is searchable.
func TestMakeInstallPutsTheUnitWhereTheDynamicUserReadsIt(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(root(t), "Makefile"))
	require.NoError(t, err)
	makefile := string(data)
	for _, want := range []string{
		"install -m 0644 systemd/flagd.service /etc/systemd/system/flagd.service",
		"install -d -m 0755 /etc/flagd",
		"install -m 0644 systemd/flags.json /etc/flagd/flags.json",
	} {
		require.Contains(t, makefile, want)
	}
}
