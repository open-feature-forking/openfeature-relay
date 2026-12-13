package build

import (
	"crypto/sha256"
	"debug/buildinfo"
	"os"
	"os/exec"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// reproducibleFlags are the Go build flags of a reproducible build: -trimpath keeps the build directory out of the
// binary, and -buildvcs=false keeps the version control stamp out, so a copy of a repository builds the same bytes.
const reproducibleFlags = "-trimpath -buildvcs=false"

// commitDate is the author and committer date of the commit a fixture is made of.
const commitDate = "2026-01-02T03:04:05+00:00"

// epoch is SOURCE_DATE_EPOCH for 2026-01-01T00:00:00Z.
const epoch = "1767225600"

// commit makes the fixture a git repository with one commit whose author, committer and dates are fixed, so that two
// fixtures of the same files have the same commit.
func (f *fixture) commit(t *testing.T) {
	t.Helper()
	git := func(args ...string) {
		t.Helper()
		// the user's signing configuration stays out of the fixture's commit
		cmd := exec.Command("git", append([]string{"-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...)
		cmd.Dir = f.dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=relay", "GIT_AUTHOR_EMAIL=relay@example.test", "GIT_AUTHOR_DATE="+commitDate,
			"GIT_COMMITTER_NAME=relay", "GIT_COMMITTER_EMAIL=relay@example.test", "GIT_COMMITTER_DATE="+commitDate)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init", "-q")
	git("add", "-A")
	git("commit", "-q", "-m", "distribution")
}

// withGoFlags sets GOFLAGS of an environment, keeping the module cache flag options gives it.
func withGoFlags(env []string, flags string) []string {
	return append(slices.Clone(env), "GOFLAGS=-modcacherw "+flags)
}

// withoutEnv returns an environment without the variable, for the test's own process and the Go Toolchain.
func withoutEnv(t *testing.T, name string) {
	t.Helper()
	t.Setenv(name, "")
	require.NoError(t, os.Unsetenv(name))
}

// build runs the Builder on the fixture and returns the binary it built.
func build(t *testing.T, f *fixture, opts Options) (string, []byte) {
	t.Helper()
	res, err := Run(ctx, f.load(t), opts)
	require.NoError(t, err)
	bin, err := os.ReadFile(res.Binary)
	require.NoError(t, err)
	return res.Binary, bin
}

// TestBuildsOfOneManifestAreIdentical builds the same distribution from the same commit in two directories, with the
// reproducible flags and no date given, and compares the binaries. The second build starts a second after the first,
// so that a date from the wall clock differs.
func TestBuildsOfOneManifestAreIdentical(t *testing.T) {
	withoutEnv(t, "SOURCE_DATE_EPOCH")
	var sums [][32]byte
	for i := range 2 {
		if i == 1 {
			time.Sleep(1100 * time.Millisecond)
		}
		f := setup(t, "file", "flagdformat", "flagdeval", "ofrep")
		f.commit(t)
		opts, _ := options(t)
		opts.Date = ""
		opts.Tool.Env = withGoFlags(opts.Tool.Env, reproducibleFlags)

		bin, data := build(t, f, opts)

		require.NotContains(t, string(data), f.dir, "the binary holds the build directory %s", f.dir)
		info, err := buildinfo.ReadFile(bin)
		require.NoError(t, err)
		require.Contains(t, info.Settings, debug.BuildSetting{Key: "-trimpath", Value: "true"}, "the flags reached the Go Toolchain")
		sums = append(sums, sha256.Sum256(data))
	}
	require.Equal(t, sums[0], sums[1], "two builds of one commit in two directories give the same binary")
}

// TestDefaultBuildKeepsTheSourcePath pins the default build flags: without the reproducible flags, the binary keeps
// the build directory. Whether the default becomes reproducible is the maintainer's
// decision (see the pull request).
func TestDefaultBuildKeepsTheSourcePath(t *testing.T) {
	withoutEnv(t, "SOURCE_DATE_EPOCH")
	f := setup(t, "file", "flagdformat", "flagdeval", "ofrep")
	opts, _ := options(t)
	opts.Date = ""

	_, data := build(t, f, opts)

	require.Contains(t, string(data), f.dir)
}

// TestDateHonoursSourceDateEpoch pins that SOURCE_DATE_EPOCH, when set, is the build date, in UTC.
func TestDateHonoursSourceDateEpoch(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", epoch)
	f := setup(t, "file", "flagdformat", "flagdeval", "ofrep")
	opts, _ := options(t)
	opts.Date = ""

	bin, _ := build(t, f, opts)

	fields := runFields(t, bin)
	require.Equal(t, "2026-01-01T00:00:00Z", fields[3], "the date stamped by the binary")
}

// TestDateFallsBackToTheCommitTime pins that without SOURCE_DATE_EPOCH the build date is the committer date of the
// commit the manifest's directory is at, in UTC.
func TestDateFallsBackToTheCommitTime(t *testing.T) {
	withoutEnv(t, "SOURCE_DATE_EPOCH")
	f := setup(t, "file", "flagdformat", "flagdeval", "ofrep")
	f.commit(t)
	opts, _ := options(t)
	opts.Date = ""

	bin, _ := build(t, f, opts)

	fields := runFields(t, bin)
	require.Equal(t, "2026-01-02T03:04:05Z", fields[3], "the date stamped by the binary")
}

// TestDateWithoutCommitOrEpochIsUnknown pins that a build with neither SOURCE_DATE_EPOCH nor a commit stamps unknown,
// never the wall clock.
func TestDateWithoutCommitOrEpochIsUnknown(t *testing.T) {
	withoutEnv(t, "SOURCE_DATE_EPOCH")
	f := setup(t, "file", "flagdformat", "flagdeval", "ofrep")
	opts, _ := options(t)
	opts.Date = ""

	bin, _ := build(t, f, opts)

	fields := runFields(t, bin)
	require.Equal(t, "unknown", fields[3], "the date stamped by the binary")
}

// TestInvalidSourceDateEpochFails pins that a SOURCE_DATE_EPOCH which is not digits of seconds up to the end of year 9999
// stops the build before anything is generated.
func TestInvalidSourceDateEpochFails(t *testing.T) {
	for _, epoch := range []string{"-5", "abc", "1e3", "1767225600.5", " 1767225600", "253402300800", "99999999999999"} {
		t.Run(epoch, func(t *testing.T) {
			t.Setenv("SOURCE_DATE_EPOCH", epoch)
			f := setup(t, "file", "flagdformat", "flagdeval", "ofrep")
			opts, _ := options(t)
			opts.Date = ""

			_, err := Run(ctx, f.load(t), opts)

			require.ErrorContains(t, err, "SOURCE_DATE_EPOCH")
			require.NoDirExists(t, filepath.Join(f.dir, "out"), "nothing is generated")
		})
	}
}

// TestLastSecondOfYear9999 pins the largest SOURCE_DATE_EPOCH the Builder accepts.
func TestLastSecondOfYear9999(t *testing.T) {
	t.Setenv("SOURCE_DATE_EPOCH", "253402300799")
	f := setup(t, "file", "flagdformat", "flagdeval", "ofrep")
	opts, _ := options(t)
	opts.Date = ""

	bin, _ := build(t, f, opts)

	require.Equal(t, "9999-12-31T23:59:59Z", runFields(t, bin)[3])
}

// runFields runs the binary, which prints its name, version, commit, date and component count, and returns the fields.
func runFields(t *testing.T, bin string) []string {
	t.Helper()
	out, err := exec.Command(bin).Output()
	require.NoError(t, err)
	fields := strings.Fields(string(out))
	require.Len(t, fields, 5, "the output of the binary: %q", out)
	return fields
}
