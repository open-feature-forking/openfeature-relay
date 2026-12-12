package testbed

// Image-level tests of what the description of the control API says and the contract of testbed_test.go does not
// pin: the optional operations, unknown paths, the health endpoints, the TLS certificate, the configurations the image
// has, concurrent control calls, a failing /change, and the promises of /start, /stop, /change and /reset. Every
// exchange of the control port is also validated against the description (see bed.call).
//
// A promise the launchpad does not keep is not hidden: its branch says what the launchpad does, and the PR lists it.

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestTestbedDescription(t *testing.T) {
	t.Run("optional-operations", testOptionalOperations)
	t.Run("unknown-paths-and-methods", testUnknownPaths)
	t.Run("promises", testPromises)
	t.Run("launchpad-v4", testLaunchpadV4)
	t.Run("reset", testReset)
	t.Run("health-endpoints", testHealthEndpoints)
	t.Run("tls-certificate", testTLSCertificate)
	t.Run("configurations", testConfigurations)
	t.Run("concurrent-calls", testConcurrentCalls)
	t.Run("change-failure", testChangeFailure)
}

// testOptionalOperations: /reset and /healthz are OPTIONAL in the description. The launchpad does not have them and
// answers 404, which the description allows; the relay testbed has both.
func testOptionalOperations(t *testing.T) {
	b := startBed(t)
	reset := b.call(http.MethodPost, "/reset")
	health := b.call(http.MethodGet, "/healthz")
	if kind(t) != kindRelay {
		require.Equal(t, 404, reset.code, "the launchpad has no /reset, and the description allows 404")
		require.Equal(t, 404, health.code, "the launchpad has no /healthz, and the description allows 404")
		require.Equal(t, 404, b.call(http.MethodHead, "/healthz").code, "nor does it answer HEAD /healthz")
		return
	}
	require.Equal(t, 200, reset.code)
	require.Equal(t, 200, health.code)
	require.Equal(t, `{"status":"ok"}`+"\n", health.body)
	require.Equal(t, "application/json", health.ctype)
	// HEAD is in the Allow of /healthz: 200, the headers of the GET and no body
	head := b.call(http.MethodHead, "/healthz")
	require.Equal(t, 200, head.code)
	require.Equal(t, "application/json", head.ctype)
	require.Empty(t, head.body)
}

// testUnknownPaths: a path the description lacks is a plain 404, whatever the method. A path it has answers any method on the launchpad,
// and its own methods only on the relay testbed (405 with an Allow header).
func testUnknownPaths(t *testing.T) {
	b := startBed(t)
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodDelete} {
		for _, path := range []string{"/nope", "/", "/start/extra", "/START", "/healthz/x"} {
			r, err := b.do(method, path)
			require.NoError(t, err)
			require.Equal(t, 404, r.code, "%s %s", method, path)
			require.Equal(t, "text/plain; charset=utf-8", r.ctype, "%s %s", method, path)
			require.Equal(t, "404 page not found\n", r.body, "%s %s", method, path)
		}
	}
	if kind(t) != kindRelay {
		// the launchpad (3.x and 4.x) answers any method, though the description has POST (and GET for /healthz)
		for _, method := range []string{http.MethodPut, http.MethodDelete, http.MethodGet} {
			r := b.call(method, "/stop")
			require.Equal(t, 200, r.code, method)
			require.Equal(t, 200, b.call(http.MethodPost, "/start").code)
		}
		return
	}
	// the relay testbed answers a method the description does not have with 405 and an Allow header, and does nothing
	for path, allow := range map[string]string{
		"/start": "GET, POST", "/stop": "GET, POST", "/restart": "GET, POST", "/change": "GET, POST", "/reset": "POST", "/healthz": "GET, HEAD",
	} {
		for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodPost, http.MethodHead, http.MethodOptions} {
			if strings.Contains(allow, method) {
				continue
			}
			req, err := http.NewRequest(method, "http://"+b.addr(portControl)+path, nil)
			require.NoError(t, err)
			resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
			require.NoError(t, err)
			resp.Body.Close()
			require.Equal(t, 405, resp.StatusCode, "%s %s", method, path)
			require.Equal(t, allow, resp.Header.Get("Allow"), "%s %s", method, path)
		}
	}
	// the one exception, listed in openapi_test.go (launchpadGET): the released Go test harness uses GET
	require.Equal(t, 200, b.call(http.MethodGet, "/stop").code)
	require.Equal(t, 200, b.call(http.MethodGet, "/start").code)
	b.waitReady(5 * time.Second)
	b.requireNeverRefused(portEvaluation, time.Second) // a refused method stops nothing
}

// resolved evaluates changing-flag once, with no wait.
func (b *bed) resolved() string {
	b.t.Helper()
	value, code := b.resolveString(nil, "changing-flag")
	require.Equal(b.t, 200, code, "changing-flag is served")
	return value
}

// held reports a promise of the description. The relay testbed keeps it, and the test requires that. The launchpad may
// not: its result is logged as a DISAGREEMENT, and does not fail the test, because a race window is not deterministic.
func held(t *testing.T, kept bool, promise string) {
	t.Helper()
	if kind(t) == kindRelay {
		require.True(t, kept, "the relay testbed breaks the promise: %s", promise)
		return
	}
	if !kept {
		t.Logf("DISAGREEMENT (launchpad): %s", promise)
	} else {
		t.Logf("kept (launchpad): %s", promise)
	}
}

// testPromises: the MUSTs of /start, /stop, /restart and /change.
func testPromises(t *testing.T) {
	b := startBed(t)
	require.Equal(t, "foo", b.resolved())

	// /change: the new value is served when the answer comes, durable, toggling between two values
	require.Equal(t, 200, b.call(http.MethodPost, "/change").code)
	held(t, b.resolved() == "bar", "/change does not return until the new value is served")

	// /restart preserves flag state across the outage
	require.Equal(t, 200, b.call(http.MethodPost, "/restart?seconds=1").code)
	b.requireRefused(portEvaluation)
	b.waitReady(30 * time.Second)
	require.Equal(t, "bar", b.resolved(), "an outage is observable as availability only, not as a change of values")

	// /stop of a stopped backend succeeds; /stop keeps the container running (the control port answers)
	require.Equal(t, 200, b.call(http.MethodPost, "/stop").code)
	require.Equal(t, 200, b.call(http.MethodPost, "/stop").code)
	b.requireRefused(portEvaluation)

	// /stop then /start of the same configuration: /start seeds the baseline, so the change is discarded
	require.Equal(t, 200, b.call(http.MethodPost, "/start?config=default").code)
	// the description: "MUST NOT return until the seeded flag state is actually being served"
	value, code := b.resolveString(nil, "changing-flag")
	held(t, code == 200 && value == "foo", "/start does not return until the baseline is served (changing-flag resolved to "+value+", status "+http.StatusText(code)+")")
	b.waitReady(20 * time.Second)
	value, _ = b.resolveString(nil, "changing-flag")
	held(t, value == "foo", "/start discards the mutation of an earlier /change")

	// /start of a running backend is not an error
	require.Equal(t, 200, b.call(http.MethodPost, "/start").code)
	b.waitReady(20 * time.Second)
}

// testLaunchpadV4: what the 4.x launchpad adds to the 3.x one, and the relay testbed keeps as well: /start restores the
// baseline of a running backend, and /start and /change answer only once the new state is served, so the first evaluation
// after the answer sees it, with no wait in between. Repeated, because a promise that holds most of the time is not kept.
func testLaunchpadV4(t *testing.T) {
	if kind(t) == kindLaunchpad {
		t.Skip("the 3.x launchpad does not keep these promises: see testPromises")
	}
	b := startBed(t)
	require.Equal(t, "foo", b.resolved())

	for i := 0; i < 5; i++ {
		require.Equal(t, 200, b.call(http.MethodPost, "/change").code)
		require.Equal(t, "bar", b.resolved(), "/change answered before bar was served (round %d)", i)
		require.Equal(t, 200, b.call(http.MethodPost, "/change").code)
		require.Equal(t, "foo", b.resolved(), "/change answered before foo was served (round %d)", i)
		require.Equal(t, 200, b.call(http.MethodPost, "/change").code)
		require.Equal(t, "bar", b.resolved(), "/change answered before bar was served (round %d)", i)

		// /start of the running backend discards the change, and answers once the baseline is served
		require.Equal(t, 200, b.call(http.MethodPost, "/start").code)
		require.Equal(t, "foo", b.resolved(), "/start answered before the baseline was served (round %d)", i)
	}

	// Where the two differ: the relay testbed's /start serves the baseline whatever the state of the backend; the 4.x
	// launchpad's restores it only when it reuses a running, ready backend of the same configuration (no pending restart),
	// and every other start keeps the state of the earlier /change. Pinned, so a beta that changes it fails the test and the
	// difference is revisited. A start of a backend that is not ready (crashed) is the third such case; it is not pinned
	// because the contract has no way to crash flagd.
	for _, c := range []struct {
		name  string
		setup func() // runs after a /change, and leaves the backend in the state under test
		start string
	}{
		{"/start after /stop", func() { b.requireOK(t, "/stop"); b.requireRefused(portEvaluation) }, "/start?config=default"},
		{"/start of another configuration on a running backend", func() {}, "/start?config=sync-payload"},
		{"/start while a /restart is pending", func() { b.requireOK(t, "/restart?seconds=30") }, "/start?config=default"},
	} {
		// twice: the second start reuses the running default backend, which restores the baseline on the 4.x launchpad too, whatever
		// the previous case left behind
		for i := 0; i < 2; i++ {
			require.Equal(t, 200, b.call(http.MethodPost, "/start?config=default").code)
			b.waitReady(20 * time.Second)
		}
		require.Equal(t, "foo", b.resolved(), "%s starts from the baseline", c.name)
		require.Equal(t, 200, b.call(http.MethodPost, "/change").code)
		c.setup()
		require.Equal(t, 200, b.call(http.MethodPost, c.start).code, c.name)
		value := b.resolved()
		if kind(t) == kindRelay {
			require.Equal(t, "foo", value, "%s answered before the baseline was served", c.name)
			continue
		}
		require.Equal(t, "bar", value, "%s: the 4.x launchpad keeps the change", c.name)
		t.Logf("DIFFERENCE (launchpad-v4): %s serves %q, the state of the earlier /change; the relay testbed serves the baseline", c.name, value)
	}
}

// testReset: /reset restores the baseline without an outage, and does not start a stopped backend. The launchpad has
// no /reset (see testOptionalOperations).
func testReset(t *testing.T) {
	if kind(t) != kindRelay {
		t.Skip("the launchpad has no /reset")
	}
	b := startBed(t)
	events := b.openStream(portEvaluation, evaluationPath+"EventStream")
	events.first(t)

	require.Equal(t, 200, b.call(http.MethodPost, "/change").code)
	require.Equal(t, "bar", b.resolved())
	require.Equal(t, 200, b.call(http.MethodPost, "/reset").code)
	require.Equal(t, "foo", b.resolved(), "the baseline is served when the answer comes")

	// no outage: the open stream is still open, and the port never refused
	select {
	case end := <-events.end:
		t.Fatalf("the stream ended during /reset: %s", end)
	case <-time.After(time.Second):
	}
	require.False(t, b.refused(portEvaluation))

	// the next change toggles from the baseline again, and the rendered file follows
	require.Equal(t, 200, b.call(http.MethodPost, "/change").code)
	require.Equal(t, "bar", b.resolved())
	changed, err := b.allFlags()
	require.NoError(t, err)
	require.Equal(t, 200, b.call(http.MethodPost, "/reset").code)
	reset, err := b.allFlags()
	require.NoError(t, err)
	require.NotEqual(t, string(changed), string(reset))
	start, err := os.ReadFile(filepath.Join("testdata", "allFlags.start.json"))
	require.NoError(t, err)
	require.Equal(t, string(start), string(reset), "the rendered file is the one of the start")

	// a stopped backend stays stopped, and /start serves the baseline
	require.Equal(t, 200, b.call(http.MethodPost, "/change").code)
	require.Equal(t, 200, b.call(http.MethodPost, "/stop").code)
	require.Equal(t, 200, b.call(http.MethodPost, "/reset").code)
	b.requireStaysRefused(portEvaluation, 2*time.Second)
	require.Equal(t, 200, b.call(http.MethodGet, "/healthz").code, "the control API answers during the outage")
	require.Equal(t, 200, b.call(http.MethodPost, "/start").code)
	b.waitReady(20 * time.Second)
	require.Equal(t, "foo", b.resolved())
}

// testHealthEndpoints: the health endpoints of flagd on the management port, which the suites wait on, answer 200
// when flagd runs and refuse during an outage.
func testHealthEndpoints(t *testing.T) {
	b := startBed(t)
	get := func(path string) int {
		resp, err := (&http.Client{Timeout: 3 * time.Second}).Get("http://" + b.addr(portManagement) + path)
		if err != nil {
			return -1
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}
	require.Equal(t, 200, get("/healthz"))
	require.Equal(t, 200, get("/readyz"))
	require.Equal(t, 200, b.call(http.MethodPost, "/stop").code)
	b.requireRefused(portManagement)
	require.Equal(t, -1, get("/healthz"))
	require.Equal(t, -1, get("/readyz"))
	require.Equal(t, 200, b.call(http.MethodPost, "/start").code)
	b.waitReady(20 * time.Second)
	require.Equal(t, 200, get("/healthz"))
}

// testTLSCertificate: the ssl configuration's server certificate is for localhost, chains to the custom root CA of the
// image, and does not expire within the next 30 days (the image generates it for 365 days at its build).
func testTLSCertificate(t *testing.T) {
	b := startBed(t)
	ca := filepath.Join(t.TempDir(), "ca.crt")
	docker(t, "cp", b.id+":/ssl/custom-root-cert.crt", ca)
	pemBytes, err := os.ReadFile(ca)
	require.NoError(t, err)
	block, _ := pem.Decode(pemBytes)
	require.NotNil(t, block)
	root, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	require.True(t, root.IsCA, "the custom root is a CA")
	require.True(t, root.NotAfter.After(time.Now().Add(30*24*time.Hour)), "the root CA expires %s", root.NotAfter)

	require.Equal(t, 200, b.call(http.MethodPost, "/start?config=ssl").code)
	pool := x509.NewCertPool()
	require.True(t, pool.AppendCertsFromPEM(pemBytes))
	conn, err := tls.DialWithDialer(&dialerWithTimeout, "tcp", b.addr(portEvaluation),
		&tls.Config{RootCAs: pool, ServerName: "localhost", MinVersion: tls.VersionTLS12})
	require.NoError(t, err, "the certificate verifies against the custom root for localhost")
	defer conn.Close()
	leaf := conn.ConnectionState().PeerCertificates[0]
	require.Contains(t, append(leaf.DNSNames, leaf.Subject.CommonName), "localhost")
	require.True(t, leaf.NotAfter.After(time.Now().Add(30*24*time.Hour)), "the server certificate expires %s", leaf.NotAfter)
	require.True(t, leaf.NotBefore.Before(time.Now()))
	require.Equal(t, 200, b.call(http.MethodPost, "/start?config=default").code)
}

// testConfigurations: the configurations of the image are those of the launchpad's configs directory in the
// test-harness submodule, and each starts. A configuration upstream adds fails this test until it is looked at.
func testConfigurations(t *testing.T) {
	b := startBed(t)
	entries, err := os.ReadDir(launchpadConfigsDir)
	require.NoError(t, err, "git submodule update --init test-harness")
	var want []string
	for _, e := range entries {
		want = append(want, strings.TrimSuffix(e.Name(), ".json"))
	}
	var got []string
	for _, name := range strings.Fields(docker(t, "exec", b.id, "ls", "/configs")) {
		got = append(got, strings.TrimSuffix(name, ".json"))
	}
	sort.Strings(want)
	sort.Strings(got)
	require.Equal(t, want, got, "the configurations of the image are the ones of the test-harness submodule")
	require.Contains(t, got, "default", "the description requires the name default")

	for _, name := range want {
		require.Equal(t, 200, b.call(http.MethodPost, "/start?config="+name).code, name)
		b.waitReady(20 * time.Second)
	}
	require.Equal(t, 200, b.call(http.MethodPost, "/start?config=default").code)
}

// testConcurrentCalls: control calls that overlap are all answered as described, and leave flagd serving.
func testConcurrentCalls(t *testing.T) {
	b := startBed(t)
	type result struct {
		method, path string
		r            reply
		err          error
	}
	run := func(paths ...string) []result {
		results := make([]result, len(paths))
		var wg sync.WaitGroup
		for i, path := range paths {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r, err := b.do(http.MethodPost, path)
				results[i] = result{http.MethodPost, path, r, err}
			}()
		}
		wg.Wait()
		for _, res := range results {
			require.NoError(t, res.err)
			b.spec.check(t, res.method, res.path, res.r)
		}
		return results
	}

	all200 := func(results []result) bool {
		for _, res := range results {
			if res.r.code != 200 {
				t.Logf("%s answered %d: %s", res.path, res.r.code, strings.TrimSpace(res.r.body))
				return false
			}
		}
		return true
	}

	// an even number of changes ends where it began
	even := all200(run("/change", "/change", "/change", "/change", "/change", "/change"))
	held(t, even, "six overlapping /change calls are all answered 200")
	if even {
		require.Eventually(t, func() bool { v, code := b.resolveString(nil, "changing-flag"); return code == 200 && v == "foo" },
			10*time.Second, 100*time.Millisecond, "six toggles end at the baseline")
	}

	// calls of different kinds, one of which restarts
	mixed := all200(run("/change", "/restart?seconds=0", "/change", "/start?config=default", "/change"))
	held(t, mixed, "overlapping /change, /restart and /start calls are all answered 200")
	b.waitReady(30 * time.Second)

	// whatever the overlap did, a start brings the baseline back
	require.Equal(t, 200, b.call(http.MethodPost, "/start?config=default").code)
	b.waitReady(20 * time.Second)
	var final string
	require.Eventually(t, func() bool { var code int; final, code = b.resolveString(nil, "changing-flag"); return code == 200 },
		10*time.Second, 100*time.Millisecond, "flagd serves after the overlapping calls")
	held(t, final == "foo", "/start serves the baseline after overlapping calls (changing-flag is "+final+")")
}

// testChangeFailure: a /change that fails answers 500 as text/plain, the only answer that is not JSON. How a failure is
// caused depends on the image: the launchpad toggles the file /rawflags/changing-flag.json, the relay testbed renders
// /flags/allFlags.json.
func testChangeFailure(t *testing.T) {
	b := startBed(t)
	if kind(t) != kindRelay {
		docker(t, "exec", b.id, "sh", "-c", "echo '{not json' > /rawflags/changing-flag.json")
	} else {
		// the render replaces the file; a directory in its place cannot be replaced
		require.NoError(t, os.Remove(filepath.Join(b.flags, "allFlags.json")))
		require.NoError(t, os.Mkdir(filepath.Join(b.flags, "allFlags.json"), 0o755))
	}
	r := b.call(http.MethodPost, "/change")
	require.Equal(t, 500, r.code, r.body)
	require.Equal(t, "text/plain; charset=utf-8", r.ctype)
	require.True(t, strings.HasPrefix(r.body, "Failed to toggle changing flag: "), r.body)
	require.True(t, strings.HasSuffix(r.body, "\n"))
	// the control API goes on answering
	require.Equal(t, 400, b.call(http.MethodPost, "/restart?seconds=x").code)
}

var dialerWithTimeout = netDialer()

func netDialer() net.Dialer { return net.Dialer{Timeout: 5 * time.Second} }
