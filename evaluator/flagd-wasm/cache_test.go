//go:build unix

package flagdwasm

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	flagdformat "github.com/open-feature-forking/openfeature-relay/configformat/flagd"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/configformat"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/evaluator"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/logger"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/store"
	"github.com/stretchr/testify/require"
)

const cachedFlags = `{"flags":{"t":{"state":"ENABLED","variants":{"on":true,"off":false},"defaultVariant":"off",` +
	`"targeting":{"if":[{"ends_with":[{"var":"email"},"@example.com"]},"on","off"]}}}}`

// createWithSettings creates the evaluator through its factory with config and checks it evaluates a targeting rule.
func createWithSettings(t *testing.T, config map[string]any) error {
	t.Helper()
	log := logger.NewLogger(nil, false)
	st, err := store.NewStore(log, []string{"src"})
	require.NoError(t, err)
	_, err = flagdformat.NewFormat(st, log).Accept(context.Background(), configformat.Input{Source: "src", Data: cachedFlags})
	require.NoError(t, err)
	ev, err := Factory{}.Create(evaluator.Settings{Store: st, Logger: log, Config: config})
	if err != nil {
		return err
	}
	defer func() { require.NoError(t, ev.(*Evaluator).Close()) }()
	res, _, err := ev.Evaluate(context.Background(),
		evaluator.Request{FlagKey: "t", Context: map[string]any{"email": "a@example.com"}}, nil)
	require.NoError(t, err)
	require.Len(t, res, 1)
	require.Equal(t, true, res[0].Value)
	return nil
}

// files counts the regular files under dir.
func files(t *testing.T, dir string) (n int) {
	t.Helper()
	require.NoError(t, filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			n++
		}
		return err
	}))
	return n
}

func TestWithoutTheSettingNothingIsWritten(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", home)
	require.NoError(t, createWithSettings(t, nil))
	require.NoError(t, createWithSettings(t, map[string]any{}))
	require.Zero(t, files(t, home), "without compilationCacheDir the module is compiled in memory only")
}

func TestCompilationCacheIsCreatedAndReused(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "cache")
	require.NoError(t, createWithSettings(t, map[string]any{CompilationCacheDirKey: dir}))

	info, err := os.Stat(dir)
	require.NoError(t, err)
	require.Equal(t, fs.FileMode(0o700), info.Mode().Perm()&^umaskBits(), "a missing directory is created with 0700")
	require.Positive(t, files(t, dir), "the first start writes the compiled module")

	written := map[string]time.Time{}
	require.NoError(t, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			i, _ := d.Info()
			written[p] = i.ModTime()
		}
		return err
	}))
	require.NoError(t, createWithSettings(t, map[string]any{CompilationCacheDirKey: dir}))
	require.Equal(t, len(written), files(t, dir), "the second start reads the entry and writes none")
	for p, m := range written {
		i, err := os.Stat(p)
		require.NoError(t, err)
		require.Equal(t, m, i.ModTime(), "the entry %s is not rewritten", p)
	}
}

// umaskBits are the bits the process umask removes, which only make a mode stricter.
func umaskBits() fs.FileMode {
	old := syscall.Umask(0)
	syscall.Umask(old)
	return fs.FileMode(old)
}

func TestUnsafeCompilationCacheDirectoriesAreRefused(t *testing.T) {
	base := t.TempDir()
	mk := func(name string, mode fs.FileMode) string {
		p := filepath.Join(base, name)
		require.NoError(t, os.Mkdir(p, 0o700))
		require.NoError(t, os.Chmod(p, mode))
		return p
	}
	file := filepath.Join(base, "file")
	require.NoError(t, os.WriteFile(file, nil, 0o600))
	link := filepath.Join(base, "link")
	require.NoError(t, os.Symlink(mk("target", 0o700), link))

	for name, tc := range map[string]struct {
		dir  string
		want string
	}{
		"group-writable": {mk("group", 0o770), "writable by its group or by others"},
		"world-writable": {mk("world", 0o707), "writable by its group or by others"},
		"a file":         {file, "is not a directory"},
		"a symlink":      {link, "is a symbolic link"},
	} {
		t.Run(name, func(t *testing.T) {
			err := createWithSettings(t, map[string]any{CompilationCacheDirKey: tc.dir})
			require.ErrorContains(t, err, tc.want)
			require.ErrorContains(t, err, CompilationCacheDirKey)
		})
	}
}

func TestCompilationCacheDirectoryOfAnotherUserIsRefused(t *testing.T) {
	info, err := os.Lstat(t.TempDir())
	require.NoError(t, err)
	st := *info.Sys().(*syscall.Stat_t)
	st.Uid++
	require.ErrorContains(t, checkOwner(otherOwner{info, &st}), "is owned by user")
}

type otherOwner struct {
	fs.FileInfo
	st *syscall.Stat_t
}

func (o otherOwner) Sys() any { return o.st }

func TestUnknownOrMalformedSettingsAreRefused(t *testing.T) {
	require.ErrorContains(t, createWithSettings(t, map[string]any{"cacheDir": "/x"}), `no setting "cacheDir"`)
	require.ErrorContains(t, createWithSettings(t, map[string]any{CompilationCacheDirKey: 3}), "must name a directory")
	require.ErrorContains(t, createWithSettings(t, map[string]any{CompilationCacheDirKey: ""}), "must name a directory")
}

// populatedCache returns a copy of a cache directory a first start has filled: the top directory, wazero's version
// subdirectory and the compiled module in it.
func populatedCache(t *testing.T) (top, sub, entry string) {
	t.Helper()
	templateOnce.Do(func() {
		templateDir, templateErr = os.MkdirTemp("", "flagd-wasm-cache-template-")
		if templateErr == nil {
			templateDir = filepath.Join(templateDir, "cache")
			templateErr = createWithSettings(t, map[string]any{CompilationCacheDirKey: templateDir})
		}
	})
	require.NoError(t, templateErr)
	top = filepath.Join(t.TempDir(), "cache")
	require.NoError(t, os.CopyFS(top, os.DirFS(templateDir)))
	require.NoError(t, filepath.WalkDir(top, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case p == top:
		case d.IsDir():
			sub = p
		default:
			entry = p
		}
		mode := fs.FileMode(0o600)
		if d.IsDir() {
			mode = 0o700
		}
		return os.Chmod(p, mode)
	}))
	require.NotEmpty(t, sub, "wazero writes a version subdirectory")
	require.NotEmpty(t, entry, "wazero writes the compiled module")
	return top, sub, entry
}

var (
	templateOnce sync.Once
	templateDir  string
	templateErr  error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if templateDir != "" {
		_ = os.RemoveAll(filepath.Dir(templateDir))
	}
	os.Exit(code)
}

// The contents of the cache directory are checked as the directory is: what wazero loads from there is executed.
func TestUnsafeCompilationCacheContentsAreRefused(t *testing.T) {
	for name, tc := range map[string]struct {
		loosen func(t *testing.T, top, sub, entry string) string // returns the path the error must name
	}{
		"subdirectory 0777": {func(t *testing.T, _, sub, _ string) string {
			require.NoError(t, os.Chmod(sub, 0o777))
			return sub
		}},
		"subdirectory 0770": {func(t *testing.T, _, sub, _ string) string {
			require.NoError(t, os.Chmod(sub, 0o770))
			return sub
		}},
		"cache file 0666": {func(t *testing.T, _, _, entry string) string {
			require.NoError(t, os.Chmod(entry, 0o666))
			return entry
		}},
		"cache file 0620": {func(t *testing.T, _, _, entry string) string {
			require.NoError(t, os.Chmod(entry, 0o620))
			return entry
		}},
		"symlinked cache file": {func(t *testing.T, _, _, entry string) string {
			elsewhere := filepath.Join(t.TempDir(), "module")
			require.NoError(t, os.Rename(entry, elsewhere))
			require.NoError(t, os.Symlink(elsewhere, entry))
			return entry
		}},
		"symlinked subdirectory": {func(t *testing.T, _, sub, _ string) string {
			elsewhere := filepath.Join(t.TempDir(), "version")
			require.NoError(t, os.Rename(sub, elsewhere))
			require.NoError(t, os.Symlink(elsewhere, sub))
			return sub
		}},
	} {
		t.Run(name, func(t *testing.T) {
			top, sub, entry := populatedCache(t)
			path := tc.loosen(t, top, sub, entry)
			err := createWithSettings(t, map[string]any{CompilationCacheDirKey: top})
			require.Error(t, err)
			require.ErrorContains(t, err, CompilationCacheDirKey)
			require.ErrorContains(t, err, path, "the error names the entry")
		})
	}
}

// A top directory with group read and search but no write (0750) is accepted when nothing in it is writable by
// others: the contents are checked too.
func TestGroupReadableCompilationCacheIsAccepted(t *testing.T) {
	top, sub, entry := populatedCache(t)
	require.NoError(t, os.Chmod(top, 0o750))
	require.NoError(t, os.Chmod(sub, 0o750))
	require.NoError(t, os.Chmod(entry, 0o640))
	require.NoError(t, createWithSettings(t, map[string]any{CompilationCacheDirKey: top}))
}

// An entry of another user is refused; without root the owner is faked.
func TestCompilationCacheEntryOfAnotherUserIsRefused(t *testing.T) {
	_, _, entry := populatedCache(t)
	info, err := os.Lstat(entry)
	require.NoError(t, err)
	st := *info.Sys().(*syscall.Stat_t)
	st.Uid++
	err = checkEntry(entry, otherOwner{info, &st})
	require.ErrorContains(t, err, entry)
	require.ErrorContains(t, err, "is owned by user")
}
