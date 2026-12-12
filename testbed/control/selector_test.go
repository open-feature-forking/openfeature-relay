package control

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// selectorTarget is a fake target that also serves the selector files, and records what it is handed.
type selectorTarget struct {
	*fakeTarget
	mu     sync.Mutex
	loads  []string
	data   map[string][]byte
	loadFn func(ctx context.Context, name string) error
}

func (s *selectorTarget) LoadSelector(ctx context.Context, name string, data []byte, version string) error {
	s.record("load-selector:" + name)
	s.mu.Lock()
	fn := s.loadFn
	s.mu.Unlock()
	if fn != nil {
		if err := fn(ctx, name); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.data == nil {
		s.data = map[string][]byte{}
	}
	s.loads = append(s.loads, name+"@"+version)
	s.data[name] = data
	return nil
}

func (s *selectorTarget) setLoadSelector(fn func(context.Context, string) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadFn = fn
}

func (s *selectorTarget) held(name string) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data[name]
}

// newSelectorServer is newTestServer on a target that is a SelectorLoader.
func newSelectorServer(t *testing.T) (*testServer, *selectorTarget) {
	t.Helper()
	target := &selectorTarget{fakeTarget: &fakeTarget{}}
	ts := newTestServer(t, target.fakeTarget, nil)
	ts.Server.target = target // nothing has loaded a selector file yet
	return ts, target
}

func (ts *testServer) renderedSelector(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(filepath.Dir(ts.render), name))
	require.NoError(t, err)
	return data
}

func rawSelector(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "rawflags", name))
	require.NoError(t, err)
	return data
}

// TestSelectorFilesRenderedAsTheyAre pins the launchpad's copy of the selector files: each is written next to
// allFlags.json with the bytes of the raw flags, and a /restart removes allFlags.json only.
func TestSelectorFilesRenderedAsTheyAre(t *testing.T) {
	ts, _ := newSelectorServer(t)
	names := []string{"selector-flag-combined-metadata.json", "selector-flags.json", metadataChangeFile}
	for _, name := range names {
		require.Equal(t, rawSelector(t, name), ts.renderedSelector(t, name), name)
		data, version, ok := ts.Selector(name)
		require.True(t, ok, name)
		require.Equal(t, rawSelector(t, name), data)
		require.NotEmpty(t, version)
	}
	_, _, ok := ts.Selector("changing-flag.json")
	require.False(t, ok, "a combined flag file is no selector file")

	code, _ := ts.send(t, "/restart?seconds=60")
	require.Equal(t, 200, code)
	_, err := os.Stat(ts.render)
	require.ErrorIs(t, err, os.ErrNotExist)
	for _, name := range names {
		require.Equal(t, rawSelector(t, name), ts.renderedSelector(t, name), "a restart keeps %s", name)
	}
}

// TestChangeTogglesTheMetadataChangeFile pins the launchpad's /change on the metadata change file: the goldens were
// recorded by running the launchpad's own toggleMetadataChangeFlags twice on testdata/rawflags.
func TestChangeTogglesTheMetadataChangeFile(t *testing.T) {
	ts, target := newSelectorServer(t)
	for i, want := range []string{"metadata-change1", "metadata-change2"} {
		code, body := ts.send(t, "/change")
		require.Equal(t, 200, code, body)
		require.Equal(t, golden(t, want), ts.renderedSelector(t, metadataChangeFile), "after change %d", i+1)
		require.Equal(t, golden(t, want), target.held(metadataChangeFile), "the target holds what is rendered")
		data, _, _ := ts.Selector(metadataChangeFile)
		require.Equal(t, golden(t, want), data)
	}
	require.Equal(t, rawSelector(t, "selector-flags.json"), ts.renderedSelector(t, "selector-flags.json"),
		"no other selector file changes")
	require.Equal(t, []string{"load", "load-selector:" + metadataChangeFile, "load", "load-selector:" + metadataChangeFile},
		filter(target.log(), "load"), "the changing flag first, then the metadata change file")
}

// TestStartRestoresTheMetadataChangeFile: /start restores the selector files with the combined flags, in place as in a
// full start, and loads only what it changed.
func TestStartRestoresTheMetadataChangeFile(t *testing.T) {
	ts, target := newSelectorServer(t)
	baseline, baselineVersion, _ := ts.Selector(metadataChangeFile)

	code, _ := ts.send(t, "/change")
	require.Equal(t, 200, code)
	code, _ = ts.send(t, "/start")
	require.Equal(t, 200, code)
	data, version, _ := ts.Selector(metadataChangeFile)
	require.Equal(t, baseline, data)
	require.Equal(t, baselineVersion, version)
	require.Equal(t, baseline, target.held(metadataChangeFile), "restored in place")
	require.Equal(t, baseline, ts.renderedSelector(t, metadataChangeFile))

	before := target.count("load-selector:")
	code, _ = ts.send(t, "/start")
	require.Equal(t, 200, code)
	require.Equal(t, before, target.count("load-selector:"), "nothing to restore, nothing loaded")

	code, _ = ts.send(t, "/change")
	require.Equal(t, 200, code)
	code, _ = ts.send(t, "/start?config=ssl")
	require.Equal(t, 200, code)
	data, _, _ = ts.Selector(metadataChangeFile)
	require.Equal(t, baseline, data, "a full start restores it as well")
	require.Equal(t, baseline, ts.renderedSelector(t, metadataChangeFile))
}

// TestMetadataChangeRefusedOrLate: a refusal takes the file back, a timeout keeps it, and neither renders it.
func TestMetadataChangeRefusedOrLate(t *testing.T) {
	ts, target := newSelectorServer(t)
	baseline, _, _ := ts.Selector(metadataChangeFile)

	target.setLoadSelector(func(context.Context, string) error { return errors.New("refused") })
	code, body := ts.send(t, "/change")
	require.Equal(t, 500, code)
	require.Contains(t, body, "refused")
	data, _, _ := ts.Selector(metadataChangeFile)
	require.Equal(t, baseline, data, "a refusal takes the file back")
	require.Equal(t, baseline, ts.renderedSelector(t, metadataChangeFile))

	ts.cfg.ChangeTimeout = 50 * time.Millisecond
	target.setLoadSelector(func(ctx context.Context, _ string) error { <-ctx.Done(); return ctx.Err() })
	code, body = ts.send(t, "/change")
	require.Equal(t, 500, code)
	require.Contains(t, body, "Flags were not updated in time")
	data, _, _ = ts.Selector(metadataChangeFile)
	require.NotEqual(t, baseline, data, "a timeout keeps the file: the target may take it in late")
	require.Equal(t, baseline, ts.renderedSelector(t, metadataChangeFile), "nothing is rendered")
}

// TestChangeWithoutSelectorLoader: a target that reads the selector files itself gets the rendered file only.
func TestChangeWithoutSelectorLoader(t *testing.T) {
	ts := newTestServer(t, &fakeTarget{}, nil)
	code, _ := ts.send(t, "/change")
	require.Equal(t, 200, code)
	require.Equal(t, golden(t, "metadata-change1"), ts.renderedSelector(t, metadataChangeFile))
}

// TestChangeWithoutMetadataChangeFile: raw flags without the file change the changing flag only.
func TestChangeWithoutMetadataChangeFile(t *testing.T) {
	raw := t.TempDir()
	entries, err := os.ReadDir(filepath.Join("testdata", "rawflags"))
	require.NoError(t, err)
	for _, entry := range entries {
		if entry.Name() == metadataChangeFile {
			continue
		}
		data, err := os.ReadFile(filepath.Join("testdata", "rawflags", entry.Name()))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(raw, entry.Name()), data, 0o644))
	}
	ts := newTestServer(t, &fakeTarget{}, func(c *Config) { c.RawFlags = raw })
	code, _ := ts.send(t, "/change")
	require.Equal(t, 200, code)
	require.Equal(t, golden(t, "change1"), ts.rendered(t))
}

func filter(calls []string, prefix string) []string {
	var out []string
	for _, call := range calls {
		if len(call) >= len(prefix) && call[:len(prefix)] == prefix {
			out = append(out, call)
		}
	}
	return out
}

// TestResetRestoresTheMetadataChangeFile: /reset restores the selector files with the combined flags, without a start.
func TestResetRestoresTheMetadataChangeFile(t *testing.T) {
	ts, target := newSelectorServer(t)
	baseline, _, _ := ts.Selector(metadataChangeFile)

	code, _ := ts.send(t, "/change")
	require.Equal(t, 200, code)
	starts := target.count("start-begin:")
	code, body := ts.send(t, "/reset")
	require.Equal(t, 200, code, body)
	require.Equal(t, starts, target.count("start-begin:"), "a reset starts nothing")
	data, _, _ := ts.Selector(metadataChangeFile)
	require.Equal(t, baseline, data)
	require.Equal(t, baseline, target.held(metadataChangeFile))
	require.Equal(t, baseline, ts.renderedSelector(t, metadataChangeFile))

	code, _ = ts.send(t, "/change")
	require.Equal(t, 200, code)
	target.setLoadSelector(func(context.Context, string) error { return errors.New("refused") })
	code, _ = ts.send(t, "/reset")
	require.Equal(t, 500, code)
	data, _, _ = ts.Selector(metadataChangeFile)
	require.Equal(t, golden(t, "metadata-change1"), data, "a refusal keeps the changed file")
	document, _ := ts.Document()
	require.Equal(t, golden(t, "start"), document, "the combined flags the target took in stay the baseline")
}

// timeout is a load that the target does not finish before the change timeout.
func timeout(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }

// TestResetCombinedTimeoutKeepsTheSelectorFiles: when /reset times out on the combined flags, the selector files were
// not handed over, so the server keeps the toggled file the target holds, and the next /change toggles it back.
func TestResetCombinedTimeoutKeepsTheSelectorFiles(t *testing.T) {
	ts, target := newSelectorServer(t)
	code, _ := ts.send(t, "/change")
	require.Equal(t, 200, code)
	ts.cfg.ChangeTimeout = 50 * time.Millisecond
	target.setLoad(func(ctx context.Context, _ []byte, _ string) error { return timeout(ctx) })
	selectorLoads := target.count("load-selector:")

	code, body := ts.send(t, "/reset")
	require.Equal(t, 500, code)
	require.Contains(t, body, "Flags were not updated in time")
	require.Equal(t, selectorLoads, target.count("load-selector:"), "nothing is handed over after the timeout")
	data, _, _ := ts.Selector(metadataChangeFile)
	require.Equal(t, golden(t, "metadata-change1"), data, "the server keeps what the target holds")

	target.setLoad(nil)
	code, _ = ts.send(t, "/change")
	require.Equal(t, 200, code)
	require.Equal(t, golden(t, "metadata-change2"), target.held(metadataChangeFile), "the toggle is not inverted")
}

// TestResetCombinedRefusalRestoresEverything: a refused combined load puts back the flags and the selector files.
func TestResetCombinedRefusalRestoresEverything(t *testing.T) {
	ts, target := newSelectorServer(t)
	code, _ := ts.send(t, "/change")
	require.Equal(t, 200, code)
	changed, _ := ts.Document()
	target.setLoad(func(context.Context, []byte, string) error { return errors.New("refused") })

	code, _ = ts.send(t, "/reset")
	require.Equal(t, 500, code)
	document, _ := ts.Document()
	require.Equal(t, changed, document)
	data, _, _ := ts.Selector(metadataChangeFile)
	require.Equal(t, golden(t, "metadata-change1"), data)
}

// changeTwoSelectors changes selector-flags.json and the metadata change file in the server only, as if two files had
// been toggled; the target is told it holds both.
func changeTwoSelectors(t *testing.T, ts *testServer, target *selectorTarget) map[string][]byte {
	t.Helper()
	ts.docMu.Lock()
	next := maps.Clone(ts.selectors)
	changed := map[string][]byte{}
	for _, name := range []string{"selector-flags.json", metadataChangeFile} {
		data := append(append([]byte(nil), next[name].data...), ' ')
		next[name] = selectorFile{data: data, version: name + "-changed"}
		changed[name] = data
	}
	ts.selectors = next
	ts.docMu.Unlock()
	for name, data := range changed {
		require.NoError(t, target.LoadSelector(context.Background(), name, data, name+"-changed"))
	}
	return changed
}

// TestResetSelectorFailureKeepsEachFile: when one of several selector files fails, the server keeps for each file what
// the target holds: the baseline of the files it took in (a timeout included), the previous file of the rest.
func TestResetSelectorFailureKeepsEachFile(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(ctx context.Context) error
		// the files that stay at their changed version
		kept []string
	}{
		{"refused", func(context.Context) error { return errors.New("refused") }, []string{metadataChangeFile}},
		{"late", timeout, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts, target := newSelectorServer(t)
			ts.cfg.ChangeTimeout = 50 * time.Millisecond
			changed := changeTwoSelectors(t, ts, target)
			// restoreBaseline hands them over in the order of their names: selector-flags.json first
			target.setLoadSelector(func(ctx context.Context, name string) error {
				if name == metadataChangeFile {
					return tc.fail(ctx)
				}
				return nil
			})
			code, _ := ts.send(t, "/reset")
			require.Equal(t, 500, code)
			for _, name := range []string{"selector-flags.json", metadataChangeFile} {
				data, _, _ := ts.Selector(name)
				if slices.Contains(tc.kept, name) {
					require.Equal(t, changed[name], data, "%s stays as the target holds it", name)
				} else {
					require.Equal(t, rawSelector(t, name), data, "%s is the baseline", name)
				}
			}
		})
	}
}

// TestStartInPlaceSelectorFailureStartsInFull: when the in-place /start fails on a selector file, the start is a full
// one, which restores everything.
func TestStartInPlaceSelectorFailureStartsInFull(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail func(ctx context.Context) error
	}{
		{"refused", func(context.Context) error { return errors.New("refused") }},
		{"late", timeout},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts, target := newSelectorServer(t)
			ts.cfg.ChangeTimeout = 50 * time.Millisecond
			code, _ := ts.send(t, "/change")
			require.Equal(t, 200, code)
			target.setLoadSelector(func(ctx context.Context, _ string) error { return tc.fail(ctx) })
			starts := target.count("start-begin:")

			code, body := ts.send(t, "/start")
			require.Equal(t, 200, code, body)
			require.Equal(t, starts+1, target.count("start-begin:"), "a full start follows")
			data, _, _ := ts.Selector(metadataChangeFile)
			require.Equal(t, rawSelector(t, metadataChangeFile), data)
			require.Equal(t, rawSelector(t, metadataChangeFile), ts.renderedSelector(t, metadataChangeFile))
		})
	}
}
