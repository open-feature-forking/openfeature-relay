package release

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func bash(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("the release scripts are bash scripts")
	}
}

// TestReleaseBuildDefaultsToReproducibleFlags (#369, #78 "Released binaries are built reproducibly"): release-build.sh
// builds with -trimpath -buildvcs=false unless GOFLAGS is set, and an empty GOFLAGS keeps the old behaviour. The toolchain
// is a shim that records the GOFLAGS it was called with.
func TestReleaseBuildDefaultsToReproducibleFlags(t *testing.T) {
	bash(t)
	for name, tc := range map[string]struct {
		env  []string
		want string
	}{
		"unset":    {nil, "-trimpath -buildvcs=false"},
		"empty":    {[]string{"GOFLAGS="}, ""},
		"explicit": {[]string{"GOFLAGS=-race"}, "-race"},
	} {
		t.Run(name, func(t *testing.T) {
			repo, shims, record := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "goflags")
			for _, f := range []string{"LICENSE", "README.md", "flagd/CHANGELOG.md"} {
				require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(repo, f)), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(repo, f), []byte("x"), 0o644))
			}
			require.NoError(t, os.MkdirAll(filepath.Join(repo, "flagd"), 0o755))
			require.NoError(t, os.WriteFile(filepath.Join(repo, "flagd", "main.go"), nil, 0o644))
			shim := func(name, body string) {
				require.NoError(t, os.WriteFile(filepath.Join(shims, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755))
			}
			shim("make", "true")
			shim("cyclonedx-gomod", "echo sbom")
			shim("go", `echo "$GOFLAGS" >>"`+record+`"; while [ $# -gt 0 ]; do [ "$1" = -o ] && : >"$2"; shift; done`)
			cmd := exec.Command("bash", filepath.Join(root(t), ".github/scripts/release-build.sh"), "flagd", "1.2.3", "abc", "2026-01-01", filepath.Join(repo, "out"))
			cmd.Dir = repo
			cmd.Env = append(os.Environ(), "PATH="+shims+string(os.PathListSeparator)+os.Getenv("PATH"), "RELEASE_PLATFORMS=linux/amd64")
			if tc.env == nil {
				filtered := cmd.Env[:0]
				for _, e := range cmd.Env {
					if !strings.HasPrefix(e, "GOFLAGS=") {
						filtered = append(filtered, e)
					}
				}
				cmd.Env = filtered
			}
			cmd.Env = append(cmd.Env, tc.env...)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, string(out))
			got, err := os.ReadFile(record)
			require.NoError(t, err)
			require.Equal(t, tc.want+"\n", string(got))
		})
	}
}

// TestReleasedImagesTakeTheFlags (#369): the release workflow passes GOFLAGS as a build argument to the Dockerfile of
// every published item; a Dockerfile without the ARG would ignore it and keep the build directory in the binary.
func TestReleasedImagesTakeTheFlags(t *testing.T) {
	workflow, err := os.ReadFile(filepath.Join(root(t), ".github/workflows/release-please.yaml"))
	require.NoError(t, err)
	require.Regexp(t, `(?m)^\s+GOFLAGS=-trimpath -buildvcs=false$`, string(workflow))
	items := regexp.MustCompile(`PUBLISHABLE_ITEMS: '\[(.*)\]'`).FindStringSubmatch(string(workflow))
	require.NotNil(t, items)
	for _, item := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(items[1], -1) {
		dockerfile, err := os.ReadFile(filepath.Join(root(t), item[1], "build.Dockerfile"))
		require.NoError(t, err)
		require.Regexp(t, `(?m)^ARG GOFLAGS=?$`, string(dockerfile), item[1])
	}
}

// TestReleaseDateStepNeedsTheCommitTimestamp (#369): the date step stamps the day of the commit and fails, instead of
// printing the day of the run, when the event has no commit timestamp.
func TestReleaseDateStepNeedsTheCommitTimestamp(t *testing.T) {
	bash(t)
	workflow, err := os.ReadFile(filepath.Join(root(t), ".github/workflows/release-please.yaml"))
	require.NoError(t, err)
	m := regexp.MustCompile(`(?m)^\s+run: \|\n((?:\s+.*\n){2})`).FindStringSubmatch(string(workflow))
	require.NotNil(t, m, "the date step")
	run := func(timestamp string) (string, error) {
		out := filepath.Join(t.TempDir(), "out")
		cmd := exec.Command("bash", "-e", "-c", m[1])
		cmd.Env = append(os.Environ(), "COMMIT_TIMESTAMP="+timestamp, "GITHUB_OUTPUT="+out)
		_, err := cmd.CombinedOutput()
		data, _ := os.ReadFile(out)
		return string(data), err
	}
	got, err := run("2026-12-11T23:30:00-05:00")
	require.NoError(t, err)
	require.Equal(t, "date=2026-12-12\n", got)
	_, err = run("")
	require.Error(t, err)
}
