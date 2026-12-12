package control

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The texts and status codes of the pinned launchpad, with the trailing newline of json.Encoder.
func TestAPITexts(t *testing.T) {
	ts := newTestServer(t, &fakeTarget{}, nil)

	tests := []struct {
		path string
		code int
		body string
	}{
		{"/start?config=ssl", 200, `{"status":"success","message":"flagd started successfully"}` + "\n"},
		{"/start", 200, `{"status":"success","message":"flagd started successfully"}` + "\n"},
		{"/stop", 200, `{"status":"success","message":"flagd stopped successfully"}` + "\n"},
		{"/restart?seconds=x", 400, `{"status":"error","message":"'seconds' must be a non-negative integer"}` + "\n"},
		{"/restart?seconds=-1", 400, `{"status":"error","message":"'seconds' must be a non-negative integer"}` + "\n"},
		{"/restart?seconds=0", 200, `{"status":"success","message":"flagd will restart in 0 seconds"}` + "\n"},
		{"/change", 200, `{"status":"success","message":"Default variant successfully changed to 'bar'\n"}` + "\n"},
		{"/change", 200, `{"status":"success","message":"Default variant successfully changed to 'foo'\n"}` + "\n"},
	}
	for _, tt := range tests {
		code, contentType, body := ts.call(t, http.MethodPost, tt.path)
		require.Equal(t, tt.code, code, tt.path)
		require.Equal(t, "application/json", contentType, tt.path)
		require.Equal(t, tt.body, body, tt.path)
	}
}

// The description has POST, and GET for /healthz. Any other method is 405 with an Allow header, and does nothing. The one
// exception, acceptLaunchpadGET, lets /start, /stop, /restart and /change answer GET too; HEAD is not GET.
func TestAPIAnswersTheMethodsOfTheDescription(t *testing.T) {
	for _, launchpadGET := range []bool{true, false} {
		t.Run(fmt.Sprintf("acceptLaunchpadGET=%v", launchpadGET), func(t *testing.T) {
			saved := acceptLaunchpadGET
			acceptLaunchpadGET = launchpadGET
			t.Cleanup(func() { acceptLaunchpadGET = saved })
			target := &fakeTarget{}
			ts := newTestServer(t, target, nil)
			started := target.count("start-end:default")
			post := "POST"
			if launchpadGET {
				post = "GET, POST"
			}
			for path, allow := range map[string]string{"/start": post, "/stop": post, "/restart": post, "/change": post, "/reset": "POST", "/healthz": "GET, HEAD"} {
				for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodHead, http.MethodOptions} {
					if strings.Contains(allow, method) {
						continue
					}
					req, err := http.NewRequest(method, ts.http.URL+path, nil)
					require.NoError(t, err)
					resp, err := http.DefaultClient.Do(req)
					require.NoError(t, err)
					resp.Body.Close()
					require.Equal(t, 405, resp.StatusCode, "%s %s", method, path)
					require.Equal(t, allow, resp.Header.Get("Allow"), "%s %s", method, path)
				}
			}
			require.Equal(t, started, target.count("start-end:default"), "a refused method starts nothing")
			require.True(t, target.Ready(), "a refused method stops nothing")
			code, _, body := ts.call(t, http.MethodPost, "/stop")
			require.Equal(t, 200, code)
			require.Contains(t, body, "flagd stopped successfully")
			code, _, _ = ts.call(t, http.MethodGet, "/start")
			if launchpadGET {
				require.Equal(t, 200, code, "GET /start is the launchpad exception")
			} else {
				require.Equal(t, 405, code)
			}
		})
	}
}

// An unknown configuration is answered at once even while another call holds the lock.
func TestUnknownConfigurationDoesNotWaitForTheLock(t *testing.T) {
	ts := newTestServer(t, &fakeTarget{}, nil)
	ts.mu.Lock() // a start or a delayed restart in progress
	defer ts.mu.Unlock()

	done := make(chan int, 1)
	go func() {
		code, _ := ts.send(t, "/start?config=nope")
		done <- code
	}()
	select {
	case code := <-done:
		require.Equal(t, 400, code)
	case <-time.After(time.Second):
		t.Fatal("the answer waited for the lock")
	}
}

func TestStopFailureIsReported(t *testing.T) {
	target := &fakeTarget{stopFn: func(context.Context) error { return errors.New("stuck") }}
	ts := newTestServer(t, target, nil)

	code, body := ts.send(t, "/stop")

	require.Equal(t, 500, code)
	require.Equal(t, `{"status":"error","message":"Failed to stop flagd: stuck"}`+"\n", body)
}

// Q24: an unknown configuration is answered 400 at once, as the description has it, naming it, and nothing is started or stopped.
func TestUnknownConfiguration(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	before := len(target.log())

	for _, name := range []string{"nope", "../default", "ssl/../default"} {
		began := time.Now()
		code, body := ts.send(t, "/start?config="+name)

		require.Less(t, time.Since(began), 100*time.Millisecond, name)
		require.Equal(t, 400, code, name)
		require.Equal(t, fmt.Sprintf(`{"status":"error","message":"Failed to start flagd: unknown configuration %s"}`, jsonQuote(name))+"\n", body)
	}
	require.Len(t, target.log(), before, "no start and no stop: the gate and the runtime stay as they were")
	require.Equal(t, "default", ts.config())
}

func jsonQuote(s string) string { return strings.ReplaceAll(fmt.Sprintf("%q", s), `"`, `\"`) }

// A target that does not have the configuration is answered the same, without a stop.
func TestUnknownConfigurationFromTheTarget(t *testing.T) {
	target := &fakeTarget{startFn: func(_ context.Context, config string) error {
		if config == "ssl" {
			return fmt.Errorf("%w %q", ErrUnknownConfiguration, config)
		}
		return nil
	}}
	ts := newTestServer(t, target, func(c *Config) { c.NoConfigs = true })
	before := len(target.log())

	code, body := ts.send(t, "/start?config=ssl")

	require.Equal(t, 400, code)
	require.Equal(t, `{"status":"error","message":"Failed to start flagd: unknown configuration \"ssl\""}`+"\n", body)
	require.Equal(t, 2, len(target.log())-before, "the start only")
	require.Zero(t, target.count("stop"))
}

// An unknown configuration changes nothing, a pending restart included: it still ends the outage.
func TestUnknownConfigurationKeepsPendingRestart(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	starts := target.count("start-end")

	ts.send(t, "/restart?seconds=1")
	code, _ := ts.send(t, "/start?config=nope")
	require.Equal(t, 400, code)

	require.Eventually(t, func() bool { return target.count("start-end") == starts+1 && target.count("open") == 2 }, 5*time.Second, 10*time.Millisecond,
		"the restart still happens, and opens the target: %v", target.log())
}

// As the launchpad's does, a start of a known configuration cancels a pending restart, whether or not it gets ready.
func TestFailedStartCancelsPendingRestart(t *testing.T) {
	target := &fakeTarget{startFn: func(_ context.Context, config string) error {
		if config == "broken" {
			return errors.New("boom")
		}
		return nil
	}}
	ts := newTestServer(t, target, nil)
	starts := target.count("start-end:default")

	ts.send(t, "/restart?seconds=1")
	code, _ := ts.send(t, "/start?config=broken")
	require.Equal(t, 500, code)

	time.Sleep(1500 * time.Millisecond)
	require.Equal(t, starts, target.count("start-end:default"), "the restart was cancelled, so the outage goes on: %v", target.log())
}

// Quirk 1 is fixed: a start that fails does not replace the configuration in use.
func TestFailedStartKeepsLastGoodConfiguration(t *testing.T) {
	target := &fakeTarget{startFn: func(_ context.Context, config string) error {
		if config == "broken" {
			return errors.New("boom")
		}
		return nil
	}}
	ts := newTestServer(t, target, nil)

	code, _ := ts.send(t, "/start?config=ssl")
	require.Equal(t, 200, code)
	code, body := ts.send(t, "/start?config=broken")
	require.Equal(t, 500, code)
	require.Equal(t, `{"status":"error","message":"Failed to start flagd: boom"}`+"\n", body)

	code, _ = ts.send(t, "/start")
	require.Equal(t, 200, code)
	code, _ = ts.send(t, "/restart?seconds=0")
	require.Equal(t, 200, code)
	require.Eventually(t, func() bool { return target.count("start-end:ssl") == 3 }, 5*time.Second, 10*time.Millisecond,
		"a bare /start and a /restart start the last good configuration: %v", target.log())
	require.Equal(t, 1, target.count("start-begin:broken"), "broken was tried once")
}

// A8: a start that does not get ready in time answers 500 "health check timed out" and leaves the target closed.
func TestStartNotReadyIn10s(t *testing.T) {
	target := &fakeTarget{startFn: func(ctx context.Context, config string) error {
		if config == "broken" {
			<-ctx.Done()
			return ctx.Err()
		}
		return nil
	}}
	ts := newTestServer(t, target, func(c *Config) { c.StartTimeout = 100 * time.Millisecond })
	stops := target.count("stop")

	began := time.Now()
	code, body := ts.send(t, "/start?config=broken")

	require.GreaterOrEqual(t, time.Since(began), 100*time.Millisecond)
	require.Equal(t, 500, code)
	require.Equal(t, `{"status":"error","message":"Failed to start flagd: flagd health check timed out"}`+"\n", body)
	require.Equal(t, stops+1, target.count("stop"), "the target is closed again")
	require.Equal(t, "default", ts.config())
}

func TestStartThatReturnsNotReadyIsAFailure(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	target.notReady.Store(true)

	code, body := ts.send(t, "/start")

	require.Equal(t, 500, code)
	require.Contains(t, body, "flagd health check timed out")
}

// A4: after /stop the target stays closed, and a pending restart does not start it again.
func TestStopUntilStart(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	starts := target.count("start-end")

	ts.send(t, "/restart?seconds=1")
	code, _ := ts.send(t, "/stop")
	require.Equal(t, 200, code)

	time.Sleep(1500 * time.Millisecond)
	require.Equal(t, starts, target.count("start-end"), "the cancelled restart did not start: %v", target.log())

	code, _ = ts.send(t, "/start")
	require.Equal(t, 200, code)
	require.Equal(t, starts+1, target.count("start-end"))
}

func TestRestartAnswersAtOnceAndStartsAfterTheDelay(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	starts := target.count("start-end")

	began := time.Now()
	code, body := ts.send(t, "/restart?seconds=1")

	require.Less(t, time.Since(began), 500*time.Millisecond)
	require.Equal(t, 200, code)
	require.Contains(t, body, "flagd will restart in 1 seconds")
	require.Equal(t, starts, target.count("start-end"), "not started yet")
	require.Eventually(t, func() bool { return target.count("start-end") == starts+1 }, 5*time.Second, 10*time.Millisecond)
	require.GreaterOrEqual(t, time.Since(began), time.Second)
}

func TestRestartWithoutSecondsUsesTheDefault(t *testing.T) {
	ts := newTestServer(t, &fakeTarget{}, func(c *Config) { c.DefaultRestartSeconds = 7 })

	_, body := ts.send(t, "/restart")

	require.Contains(t, body, "flagd will restart in 7 seconds")
}

// A later call cancels the pending restart: only the last restart starts.
func TestRestartIsCancelledByALaterRestart(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	starts := target.count("start-end")

	ts.send(t, "/restart?seconds=1")
	ts.send(t, "/restart?seconds=2")

	time.Sleep(1500 * time.Millisecond)
	require.Equal(t, starts, target.count("start-end"), "the first restart was cancelled")
	require.Eventually(t, func() bool { return target.count("start-end") == starts+1 }, 5*time.Second, 10*time.Millisecond)
	time.Sleep(300 * time.Millisecond)
	require.Equal(t, starts+1, target.count("start-end"))
}

func TestRestartIsCancelledByAStart(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	starts := target.count("start-end")

	ts.send(t, "/restart?seconds=1")
	ts.send(t, "/start")

	time.Sleep(1500 * time.Millisecond)
	require.Equal(t, starts+1, target.count("start-end"), "only the manual start ran: %v", target.log())
}

// A7: the target does not take the document in time.
func TestChangeTimesOut(t *testing.T) {
	target := &fakeTarget{loadFn: func(ctx context.Context, _ []byte, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	ts := newTestServer(t, target, func(c *Config) { c.ChangeTimeout = 100 * time.Millisecond })
	rendered := ts.rendered(t)
	document, version := ts.Document()

	code, contentType, body := ts.call(t, http.MethodPost, "/change")

	require.Equal(t, 500, code)
	require.Equal(t, "text/plain; charset=utf-8", contentType)
	require.Equal(t, "Failed to toggle changing flag: Flags were not updated in time: context deadline exceeded\n", body)
	require.Equal(t, rendered, ts.rendered(t), "nothing is rendered")
	gotDocument, gotVersion := ts.Document()
	require.NotEqual(t, document, gotDocument, "a timeout settles nothing, so the toggled document stays")
	require.NotEqual(t, version, gotVersion)

	// the target takes it in late; the next change toggles from the state that stayed
	target.setLoad(nil)
	code, body = ts.send(t, "/change")
	require.Equal(t, 200, code)
	require.Contains(t, body, "changed to 'foo'", "the toggle after the timeout starts from the toggled state")
	require.Equal(t, ts.rendered(t), func() []byte { d, _ := ts.Document(); return d }())
}

// R3-1: the target rejects the document, so nothing is rendered and the combined flags stay.
func TestLoadRejectedRendersNothing(t *testing.T) {
	target := &fakeTarget{loadFn: func(context.Context, []byte, string) error { return errors.New("flag definition rejected") }}
	ts := newTestServer(t, target, nil)
	rendered := ts.rendered(t)
	_, version := ts.Document()

	code, _, body := ts.call(t, http.MethodPost, "/change")

	require.Equal(t, 500, code)
	require.Equal(t, "Failed to toggle changing flag: flag definition rejected\n", body)
	require.Equal(t, rendered, ts.rendered(t))
	_, now := ts.Document()
	require.Equal(t, version, now)

	target.setLoad(nil)
	code, body = ts.send(t, "/change")
	require.Equal(t, 200, code)
	require.Contains(t, body, "changed to 'bar'", "the rejected toggle did not count")
}

// R3-1: the target reads the new document while it loads it, and gets its version.
func TestLoadGetsTheDocumentItCanRead(t *testing.T) {
	type seen struct {
		document, current []byte
		version, current_ string
	}
	var ts *testServer
	var got seen
	target := &fakeTarget{}
	target.setLoad(func(_ context.Context, document []byte, version string) error {
		current, currentVersion := ts.Document() // the target reads it while it loads
		got = seen{document: document, version: version, current: current, current_: currentVersion}
		return nil
	})
	ts = newTestServer(t, target, nil)

	ts.send(t, "/change")

	require.Equal(t, ts.rendered(t), got.document)
	require.Equal(t, got.document, got.current, "Document already returns what Load is handed")
	require.Equal(t, got.version, got.current_)
	require.Len(t, got.version, 64, "the digest of the document")
}

// R3-5: /change during an outage loads and renders, as the launchpad's file watcher did; the file is back while the
// ports are closed.
func TestChangeDuringOutageRenders(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)

	ts.send(t, "/restart?seconds=30")
	_, err := os.Stat(ts.render)
	require.True(t, os.IsNotExist(err), "the file is gone during the outage")
	loads := target.count("load")

	code, _ := ts.send(t, "/change")

	require.Equal(t, 200, code)
	require.Equal(t, loads+1, target.count("load"))
	document, _ := ts.Document()
	require.Equal(t, document, ts.rendered(t), "rendered again while the target is closed")
}

// /change after /stop: the target is closed and the runtime runs behind it, so the document is loaded and rendered.
func TestChangeAfterStop(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	ts.send(t, "/stop")
	loads := target.count("load")

	code, _ := ts.send(t, "/change")

	require.Equal(t, 200, code)
	require.Equal(t, loads+1, target.count("load"))
	document, _ := ts.Document()
	require.Equal(t, document, ts.rendered(t))
	require.Zero(t, target.count("start-begin")-1, "and nothing started again")
}

// R3-5: with no runtime to load into, /change fails at once and does not wait out its timeout.
func TestChangeWithNoRuntimeFailsAtOnce(t *testing.T) {
	target := &fakeTarget{loadFn: func(context.Context, []byte, string) error { return ErrNoRuntime }}
	ts := newTestServer(t, target, func(c *Config) { c.ChangeTimeout = 30 * time.Second })
	rendered := ts.rendered(t)

	began := time.Now()
	code, _, body := ts.call(t, http.MethodPost, "/change")

	require.Less(t, time.Since(began), time.Second)
	require.Equal(t, 500, code)
	require.Equal(t, "Failed to toggle changing flag: no runtime\n", body)
	require.Equal(t, rendered, ts.rendered(t))
}

func TestChangeWithoutTheChangingFlagFails(t *testing.T) {
	ts := newTestServer(t, &fakeTarget{}, func(c *Config) { c.ChangingFlag = "no-such-flag" })

	code, _, body := ts.call(t, http.MethodPost, "/change")

	require.Equal(t, 500, code)
	require.Equal(t, "Failed to toggle changing flag: no-such-flag not found in configuration\n", body)
}

// R3-6: one lock for every call, so a Load never overlaps a Start.
func TestChangeDuringStartIsSerialized(t *testing.T) {
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	target := &fakeTarget{}
	target.startFn = func(_ context.Context, config string) error {
		if config == "ssl" {
			<-release
		}
		return nil
	}
	ts := newTestServer(t, target, nil)
	// Registered after the server's own cleanup, so that it runs first: that cleanup waits for the lock which the
	// blocked start holds, and a failed assertion must not leave the test waiting for its timeout.
	t.Cleanup(releaseOnce)

	started := make(chan int, 1)
	go func() {
		code, _ := ts.send(t, "/start?config=ssl")
		started <- code
	}()
	require.Eventually(t, func() bool { return target.count("start-begin:ssl") == 1 }, 5*time.Second, 5*time.Millisecond)

	changed := make(chan int, 1)
	go func() {
		code, _ := ts.send(t, "/change")
		changed <- code
	}()
	time.Sleep(200 * time.Millisecond)
	require.Zero(t, target.count("load"), "the change waits for the start: %v", target.log())

	releaseOnce()
	require.Equal(t, 200, <-started)
	require.Equal(t, 200, <-changed)
	calls := target.log()
	require.Equal(t, []string{"start-begin:ssl", "start-end:ssl", "open", "load"}, calls[len(calls)-4:])
}

func TestChangeDuringTheDelayedStartIsSerialized(t *testing.T) {
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	t.Cleanup(releaseOnce) // after the server's cleanup, so that it runs first
	target.setStart(func(context.Context, string) error {
		<-release
		return nil
	})

	ts.send(t, "/restart?seconds=0")
	require.Eventually(t, func() bool { return target.count("start-begin") == 2 }, 5*time.Second, 5*time.Millisecond)

	changed := make(chan int, 1)
	go func() {
		code, _ := ts.send(t, "/change")
		changed <- code
	}()
	time.Sleep(200 * time.Millisecond)
	require.Zero(t, target.count("load"))

	releaseOnce()
	require.Equal(t, 200, <-changed)
}

func TestConfigDefaults(t *testing.T) {
	cfg := Config{}.WithDefaults()

	require.Equal(t, ":8080", cfg.Address)
	require.Equal(t, "/configs", cfg.Configs)
	require.Equal(t, "/rawflags", cfg.RawFlags)
	require.Equal(t, "/flags/allFlags.json", cfg.Render)
	require.Equal(t, "default", cfg.DefaultConfig)
	require.Equal(t, "changing-flag", cfg.ChangingFlag)
	require.Equal(t, [2]string{"foo", "bar"}, cfg.ChangingVariants)
	require.Equal(t, 10*time.Second, cfg.StartTimeout)
	require.Equal(t, 5*time.Second, cfg.ChangeTimeout)
	require.Equal(t, 5, cfg.DefaultRestartSeconds)
	require.Empty(t, Config{NoRender: true}.WithDefaults().Render, "rendering can be turned off")
}

// /start with the configuration in use restores the baseline flags in the running target: no Stop, no Start.
func TestStartRestoresTheBaselineInPlace(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	baseline, baselineVersion := ts.Document()
	var loaded [][]byte
	target.setLoad(func(_ context.Context, document []byte, _ string) error {
		loaded = append(loaded, document)
		return nil
	})

	code, _ := ts.send(t, "/change")
	require.Equal(t, 200, code)
	changed, _ := ts.Document()
	require.NotEqual(t, baseline, changed)
	starts, stops := target.count("start-begin"), target.count("stop")

	code, body := ts.send(t, "/start?config=default")

	require.Equal(t, 200, code)
	require.Contains(t, body, "flagd started successfully")
	require.Equal(t, starts, target.count("start-begin"), "no start: %v", target.log())
	require.Equal(t, stops, target.count("stop"), "no stop: %v", target.log())
	require.Len(t, loaded, 2)
	require.Equal(t, baseline, loaded[1])
	document, version := ts.Document()
	require.Equal(t, baseline, document)
	require.Equal(t, baselineVersion, version)
	require.Equal(t, baseline, ts.rendered(t))

	// the baseline is in force already: nothing to load
	code, _ = ts.send(t, "/start")
	require.Equal(t, 200, code)
	require.Len(t, loaded, 2)
	require.Equal(t, starts, target.count("start-begin"))
}

// /start with another configuration starts in full, from the baseline.
func TestStartOfAnotherConfigurationRestarts(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	baseline, _ := ts.Document()
	ts.send(t, "/change")
	starts := target.count("start-begin")

	code, _ := ts.send(t, "/start?config=ssl")

	require.Equal(t, 200, code)
	require.Equal(t, starts+1, target.count("start-begin"))
	require.Equal(t, "ssl", ts.config())
	document, _ := ts.Document()
	require.Equal(t, baseline, document)
	require.Equal(t, baseline, ts.rendered(t))
}

// /start after /stop starts normally, from the baseline, and opens the target again.
func TestStartAfterStopStartsInFull(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	baseline, _ := ts.Document()
	ts.send(t, "/change")
	ts.send(t, "/stop")
	starts, opens := target.count("start-begin"), target.count("open")

	code, _ := ts.send(t, "/start")

	require.Equal(t, 200, code)
	require.Equal(t, starts+1, target.count("start-begin"))
	require.Equal(t, opens+1, target.count("open"))
	document, _ := ts.Document()
	require.Equal(t, baseline, document)
}

// A restore the target refuses falls back to a full start, which cancels a pending restart as any start does.
func TestStartFallsBackWhenTheRestoreFails(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	ts.send(t, "/change")
	target.setLoad(func(context.Context, []byte, string) error { return ErrNoRuntime })
	starts := target.count("start-begin")

	code, _ := ts.send(t, "/start")

	require.Equal(t, 200, code)
	require.Equal(t, starts+1, target.count("start-begin"))
}

// An unknown configuration changes nothing: the changed flags stay and nothing is loaded or started.
func TestUnknownConfigurationKeepsTheChange(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	ts.send(t, "/change")
	changed, _ := ts.Document()
	calls := len(target.log())

	code, _ := ts.send(t, "/start?config=nope")

	require.Equal(t, 400, code)
	document, _ := ts.Document()
	require.Equal(t, changed, document)
	require.Len(t, target.log(), calls)
}

// /reset restores the baseline in the running target: the target is loaded, not restarted or stopped, and the render
// is the baseline again when the answer comes.
func TestResetRestoresTheBaselineWithoutAnOutage(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	baseline, _ := ts.Document()
	ts.send(t, "/change")
	changed, _ := ts.Document()
	require.NotEqual(t, baseline, changed)
	before := target.log()

	code, contentType, body := ts.call(t, http.MethodPost, "/reset")

	require.Equal(t, 200, code)
	require.Equal(t, "application/json", contentType)
	require.Equal(t, `{"status":"success","message":"flagd reset successfully"}`+"\n", body)
	document, _ := ts.Document()
	require.Equal(t, baseline, document)
	require.Equal(t, baseline, ts.rendered(t))
	require.Equal(t, append(before, "load"), target.log(), "one load, no stop and no start")

	// the next change toggles from the baseline again
	_, body = ts.send(t, "/change")
	require.Contains(t, body, "changed to 'bar'")
}

func TestResetOfTheBaselineLoadsNothing(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	before := target.log()

	code, _ := ts.send(t, "/reset")

	require.Equal(t, 200, code)
	require.Equal(t, before, target.log())
}

// A stopped target stays stopped: /reset resets flags, and /start is what starts.
func TestResetDoesNotStartAStoppedTarget(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	ts.send(t, "/change")
	ts.send(t, "/stop")
	starts := target.count("start-begin")

	code, _ := ts.send(t, "/reset")

	require.Equal(t, 200, code)
	require.Equal(t, starts, target.count("start-begin"))
	require.Equal(t, 1, target.count("open"), "the target was opened once, at the start of the server")
	baseline, _ := ts.Document()
	require.Equal(t, baseline, ts.rendered(t))
}

func TestResetFailureKeepsTheChange(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	ts.send(t, "/change")
	changed, _ := ts.Document()
	target.setLoad(func(context.Context, []byte, string) error { return errors.New("refused") })

	code, contentType, body := ts.call(t, http.MethodPost, "/reset")

	require.Equal(t, 500, code)
	require.Equal(t, "application/json", contentType)
	require.Equal(t, `{"status":"error","message":"Failed to reset flagd: refused"}`+"\n", body)
	document, _ := ts.Document()
	require.Equal(t, changed, document)
}

// With no runtime to load into, the baseline is what the next start serves.
func TestResetWithNoRuntimeSucceeds(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, nil)
	ts.send(t, "/change")
	target.setLoad(func(context.Context, []byte, string) error { return ErrNoRuntime })

	code, _ := ts.send(t, "/reset")

	require.Equal(t, 200, code)
	baseline, _ := ts.Document()
	require.Equal(t, baseline, ts.rendered(t))
}

// /healthz reports the control API, which is reachable during an outage.
func TestHealthzAnswersDuringAnOutage(t *testing.T) {
	ts := newTestServer(t, &fakeTarget{}, nil)
	ts.send(t, "/stop")

	code, contentType, body := ts.call(t, http.MethodGet, "/healthz")
	require.Equal(t, 200, code)
	require.Equal(t, "application/json", contentType)
	require.Equal(t, `{"status":"ok"}`+"\n", body)
}

// HEAD is in the Allow of /healthz: it is answered as the GET, with its headers and no body. The one method beyond the
// description that the conformance test lists besides the launchpad GET.
func TestHealthzAnswersHEAD(t *testing.T) {
	ts := newTestServer(t, &fakeTarget{}, nil)
	code, contentType, body := ts.call(t, http.MethodHead, "/healthz")
	require.Equal(t, 200, code)
	require.Equal(t, "application/json", contentType)
	require.Empty(t, body)
}

// As in /change, a /reset that times out settles nothing: the baseline stays the document, so the next /change toggles
// from it, and nothing is rendered.
func TestResetTimeoutKeepsTheBaseline(t *testing.T) {
	target := &fakeTarget{}
	ts := newTestServer(t, target, func(c *Config) { c.ChangeTimeout = 100 * time.Millisecond })
	baseline, _ := ts.Document()
	ts.send(t, "/change")
	rendered := ts.rendered(t)
	target.setLoad(func(ctx context.Context, _ []byte, _ string) error {
		<-ctx.Done()
		return ctx.Err()
	})

	code, contentType, body := ts.call(t, http.MethodPost, "/reset")

	require.Equal(t, 500, code)
	require.Equal(t, "application/json", contentType)
	require.Equal(t, `{"status":"error","message":"Failed to reset flagd: Flags were not updated in time: context deadline exceeded"}`+"\n", body)
	document, _ := ts.Document()
	require.Equal(t, baseline, document, "the baseline stays the document")
	require.Equal(t, rendered, ts.rendered(t), "nothing is rendered")

	// the target took the baseline in late: the next change toggles from the baseline, so it shows a change
	target.setLoad(nil)
	_, body = ts.send(t, "/change")
	require.Contains(t, body, "changed to 'bar'")
}
