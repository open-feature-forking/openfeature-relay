package testbed

// The conformance of the testbed's control API to the OpenFeature provider TCK's description of it: the OpenAPI file
// specification/assets/provider-tck/openapi/control-api.yaml of open-feature/spec, consumed at the pinned release of the
// Go module that embeds it (go.mod). The test does not author a description of its own and does not edit this one:
// where the images and the description disagree, the disagreement is listed in undescribed below and in the PR.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
	providertck "github.com/open-feature/spec/specification/assets/provider-tck"
	"github.com/stretchr/testify/require"

	"github.com/open-feature-forking/openfeature-relay/testbed/control"
)

const (
	relaySource         = "../../testbed/control/server.go"
	launchpadMain       = "../../test-harness/launchpad/main.go"
	launchpadHandlers   = "../../test-harness/launchpad/handlers/http.go"
	launchpadConfigsDir = "../../test-harness/launchpad/configs"
)

// A difference is an answer that both images give and the description does not have. The description is not changed
// for them: each is listed here, so that a new one fails the test, and one that goes away fails it too.
type difference struct {
	path   string
	status int
	// launchpad and relay say which source answers it.
	launchpad, relay bool
	// text is a plain-text answer (a prefix of the body, ends with a line feed); otherwise the answer is a JSON object
	// {"status":"error","message":<string>}.
	text string
	why  string
}

// shaped reports whether the answer has the content type and the body shape of the difference.
func (d difference) shaped(r reply) string {
	if d.text != "" {
		if r.ctype != "text/plain; charset=utf-8" || !strings.HasPrefix(r.body, d.text) || !strings.HasSuffix(r.body, "\n") {
			return fmt.Sprintf("want text/plain starting %q, got %q %q", d.text, r.ctype, r.body)
		}
		return ""
	}
	var answer struct {
		Status  string  `json:"status"`
		Message *string `json:"message"`
	}
	if r.ctype != "application/json" || json.Unmarshal([]byte(r.body), &answer) != nil || answer.Status != "error" || answer.Message == nil {
		return fmt.Sprintf(`want application/json {"status":"error","message":...}, got %q %q`, r.ctype, r.body)
	}
	return ""
}

var undescribed = []difference{
	{path: "/start", status: 500, launchpad: true, relay: true, why: "a start that did not get ready is no answer of the description. The launchpad also answers an unknown " +
		"configuration 500 {status, message}, after its readiness timeout, where the description has 400; the relay testbed answers that 400 at once"},
	{path: "/stop", status: 500, launchpad: true, relay: true, why: "the description has no failure of /stop"},
	{path: "/restart", status: 400, launchpad: true, relay: true, why: "a seconds that is not a non-negative integer is not an answer of the description"},
	{path: "/change", status: 500, launchpad: true, relay: true, text: "Failed to toggle changing flag: ", why: "the description has no failure of /change; both images answer text/plain"},
	{path: "/reset", status: 500, launchpad: false, relay: true, why: "the description has no failure of /reset"},
}

// launchpadGET lists the paths on which the relay testbed also answers GET, which the description does not have: the
// released Go test harness (go-sdk-contrib tests/flagd testframework, still at GET on its main) calls them that way.
// Interim, pending the maintainer's decision (#337); acceptLaunchpadGET in testbed/control/server.go is the one switch.
// A GET on these paths is answered as a POST and not validated against the description; every other method is 405.
var launchpadGET = map[string]bool{"/start": true, "/stop": true, "/restart": true, "/change": true}

// isHeadHealthz is the other method the relay testbed serves beyond the description: HEAD on /healthz, answered as the GET
// without a body (BR-001; the mux that serves GET serves HEAD, and lists it in Allow). The launchpad has no /healthz.
func isHeadHealthz(method, path string) bool { return method == http.MethodHead && path == "/healthz" }

func (d difference) key() string { return d.path + " " + http.StatusText(d.status) }

// conformance validates exchanges against the description.
type conformance struct {
	doc    *openapi3.T
	router routers.Router

	// methods is set for the relay testbed: a method the description does not have on a path must be answered 405.
	// The launchpad answers any method, and its answer to one the description lacks is not validated.
	methods bool

	mu   sync.Mutex
	seen map[string]bool // "METHOD /path status"
}

func loadDescription(t *testing.T) (*openapi3.T, routers.Router) {
	t.Helper()
	data, err := providertck.FS.ReadFile("openapi/control-api.yaml")
	require.NoError(t, err)
	doc, err := openapi3.NewLoader().LoadFromData(data)
	require.NoError(t, err)
	require.NoError(t, doc.Validate(context.Background()), "the description is a valid OpenAPI document")
	// the server is resolved from the compose stack at run time
	doc.Servers = openapi3.Servers{{URL: "http://localhost:8080"}}
	router, err := gorillamux.NewRouter(doc)
	require.NoError(t, err)
	return doc, router
}

func newConformance(t *testing.T) *conformance {
	t.Helper()
	doc, router := loadDescription(t)
	return &conformance{doc: doc, router: router, seen: map[string]bool{}}
}

func differenceFor(path string, status int) (difference, bool) {
	for _, d := range undescribed {
		if d.path == path && d.status == status {
			return d, true
		}
	}
	return difference{}, false
}

// check validates one exchange. A method the description does not have on a path (the images answer any method) is
// not validated; an invalid request must not get a 2xx; an answer the description lacks must be a listed difference.
func (c *conformance) check(t *testing.T, method, rawPath string, got reply) {
	t.Helper()
	problem, note := c.verdict(method, rawPath, got)
	if note != "" {
		t.Log(note)
	}
	if problem != "" {
		t.Error(problem)
	}
}

// verdict returns what is wrong with the exchange, and a note when it is a listed difference.
func (c *conformance) verdict(method, rawPath string, got reply) (problem, note string) {
	u, err := url.Parse(rawPath)
	if err != nil {
		return err.Error(), ""
	}
	c.mu.Lock()
	c.seen[method+" "+u.Path+" "+http.StatusText(got.code)] = true
	c.mu.Unlock()

	req, err := http.NewRequest(method, "http://localhost:8080"+rawPath, nil)
	if err != nil {
		return err.Error(), ""
	}
	route, params, err := c.router.FindRoute(req)
	if err != nil {
		if c.doc.Paths.Find(u.Path) == nil {
			return fmt.Sprintf("%s %s: the description does not have this path", method, rawPath), ""
		}
		if c.methods && method == http.MethodGet && launchpadGET[u.Path] {
			return "", "the listed exception: GET " + u.Path + " is answered as a POST"
		}
		if c.methods && isHeadHealthz(method, u.Path) {
			if got.code != http.StatusOK || got.body != "" {
				return fmt.Sprintf("HEAD /healthz is answered %d with body %q, not 200 without a body", got.code, got.body), ""
			}
			return "", "the listed exception: HEAD /healthz is answered as the GET without a body"
		}
		if c.methods && got.code != http.StatusMethodNotAllowed {
			return fmt.Sprintf("%s %s: the description does not have this method, and the answer is %d, not 405", method, rawPath, got.code), ""
		}
		return "", "" // the launchpad answers any method; the description has none for this one
	}
	in := &openapi3filter.RequestValidationInput{Request: req, PathParams: params, Route: route,
		Options: &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc}}
	validRequest := openapi3filter.ValidateRequest(context.Background(), in) == nil
	if !validRequest && got.code < 400 {
		return fmt.Sprintf("%s %s is not valid under the description and was answered %d", method, rawPath, got.code), ""
	}

	err = openapi3filter.ValidateResponse(context.Background(), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: in,
		Status:                 got.code,
		Header:                 http.Header{"Content-Type": {got.ctype}},
		Body:                   io.NopCloser(strings.NewReader(got.body)),
		Options:                &openapi3filter.Options{IncludeResponseStatus: true},
	})
	if err == nil {
		return "", ""
	}
	if d, ok := differenceFor(u.Path, got.code); ok {
		if bad := d.shaped(got); bad != "" {
			return fmt.Sprintf("%s %s -> %d is a listed difference, but its answer is not the listed one: %s", method, rawPath, got.code, bad), ""
		}
		return "", fmt.Sprintf("DIFFERENCE %s %s -> %d: %s", method, rawPath, got.code, d.why)
	}
	return fmt.Sprintf("%s %s -> %d %q %q does not conform to the description: %v", method, rawPath, got.code, got.ctype, got.body, err), ""
}

// sourceStatuses returns, for each path the source routes, the status codes its handler writes.
func sourceStatuses(t *testing.T, routes string, files ...string) map[string]map[int]bool {
	t.Helper()
	var main string
	var all strings.Builder
	for i, file := range files {
		data, err := os.ReadFile(file)
		require.NoError(t, err, "%s: git submodule update --init test-harness", file)
		if i == 0 {
			main = string(data)
		}
		all.Write(data)
		all.WriteString("\n")
	}
	codes := map[string]int{"OK": 200, "BadRequest": 400, "NotFound": 404, "NotImplemented": 501, "InternalServerError": 500, "ServiceUnavailable": 503}
	handler := regexp.MustCompile(routes)
	out := map[string]map[int]bool{}
	for _, m := range handler.FindAllStringSubmatch(main, -1) {
		path, name := m[1], m[2]
		def := regexp.MustCompile(`(?s)\nfunc (?:\([^)]*\) )?` + name + `\(.*?\n}\n`).FindString(all.String())
		require.NotEmpty(t, def, "the handler %s of %s", name, path)
		out[path] = map[int]bool{}
		for _, s := range regexp.MustCompile(`http\.Status(\w+)`).FindAllStringSubmatch(def, -1) {
			code, ok := codes[s[1]]
			require.True(t, ok, "status %s of %s is not in the table of the test", s[1], path)
			out[path][code] = true
		}
		if len(out[path]) == 0 {
			out[path][200] = true // a handler that writes a body writes 200
		}
	}
	return out
}

// TestDescriptionIsCompleteForTheServers (the completeness check): a path or status that a server has and the
// description lacks, or that the description requires and a server lacks, fails the test.
func TestDescriptionIsCompleteForTheServers(t *testing.T) {
	doc, _ := loadDescription(t)
	described := map[string]map[int]bool{}
	required := map[string]bool{}
	for path, item := range doc.Paths.Map() {
		described[path] = map[int]bool{}
		for _, op := range item.Operations() {
			for code := range op.Responses.Map() {
				n, err := strconv.Atoi(code)
				require.NoError(t, err)
				described[path][n] = true
			}
			required[path] = strings.Contains(op.Summary, "[REQUIRED]")
		}
	}
	require.NotEmpty(t, required)

	for _, server := range []struct {
		name      string
		statuses  map[string]map[int]bool
		isRelay   bool
		optionals bool // the server serves every OPTIONAL operation
	}{
		{"relay testbed", sourceStatuses(t, `mux\.Handle(?:Func)?\("(?:[A-Z]+ )?([^"]+)", (?:launchpadMethods\(http\.HandlerFunc\()?s\.(\w+)`, relaySource), true, true},
		{"launchpad", sourceStatuses(t, `http\.HandleFunc\("([^"]+)", handlers\.(\w+)\)`, launchpadMain, launchpadHandlers), false, false},
	} {
		t.Run(server.name, func(t *testing.T) {
			for path := range server.statuses {
				require.Contains(t, described, path, "the server has %s, the description lacks it", path)
			}
			for path, must := range required {
				if must || server.optionals {
					require.Contains(t, server.statuses, path, "the description has %s (required: %v), the server lacks it", path, must)
				}
			}
			var got []string
			for path, codes := range server.statuses {
				for code := range codes {
					if !described[path][code] {
						got = append(got, difference{path: path, status: code}.key())
					}
				}
			}
			var want []string
			for _, d := range undescribed {
				if (server.isRelay && d.relay) || (!server.isRelay && d.launchpad) {
					want = append(want, d.key())
				}
			}
			sort.Strings(got)
			sort.Strings(want)
			require.Equal(t, want, got, "the answers of the server that the description lacks are the listed differences, no more and no fewer")
		})
	}
}

// fakeTarget is a control.Target that does what its hooks say.
type fakeTarget struct {
	mu      sync.Mutex
	stopErr error
	loadErr error
	startFn func(config string) error
	started int
}

// starts is the number of Start calls so far.
func (f *fakeTarget) starts() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.started
}

func (f *fakeTarget) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *fakeTarget) Start(_ context.Context, config string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started++
	if f.startFn != nil {
		return f.startFn(config)
	}
	return nil
}
func (f *fakeTarget) Open(context.Context) error { return nil }
func (f *fakeTarget) Stop(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stopErr
}
func (f *fakeTarget) Load(context.Context, []byte, string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.loadErr
}
func (f *fakeTarget) Ready() bool { return true }

// TestRelayControlAPIConformsOnAFakeTarget runs the control API of the relay testbed on a fake target, with no
// container, and validates every answer against the description, including the answers only a failure produces.
func TestRelayControlAPIConformsOnAFakeTarget(t *testing.T) {
	dir := t.TempDir()
	configs := filepath.Join(dir, "configs")
	raw := filepath.Join(dir, "rawflags")
	require.NoError(t, os.MkdirAll(configs, 0o755))
	require.NoError(t, os.MkdirAll(raw, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(configs, "default.json"), []byte("{}"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(raw, "changing-flag.json"), []byte(
		`{"flags":{"changing-flag":{"state":"ENABLED","variants":{"foo":"foo","bar":"bar"},"defaultVariant":"foo"}}}`), 0o644))

	target := &fakeTarget{}
	srv := control.New(control.Config{Address: "127.0.0.1:0", Configs: configs, RawFlags: raw, Render: filepath.Join(dir, "flags", "allFlags.json")}, target)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
	require.Eventually(t, func() bool { return srv.Addr() != "" }, 10*time.Second, 5*time.Millisecond)
	base := "http://" + srv.Addr()

	c := newConformance(t)
	c.methods = true
	call := func(method, path string) reply {
		t.Helper()
		req, err := http.NewRequest(method, base+path, nil)
		require.NoError(t, err)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		r := reply{code: resp.StatusCode, ctype: resp.Header.Get("Content-Type"), body: string(body)}
		c.check(t, method, path, r)
		return r
	}

	method := http.MethodPost
	require.Equal(t, 200, call(method, "/start").code)
	require.Equal(t, 200, call(method, "/start?config=default").code)
	require.Equal(t, 200, call(method, "/stop").code)
	require.Equal(t, 200, call(method, "/stop").code, "a stop of a stopped backend succeeds")
	require.Equal(t, 200, call(method, "/start?config=default").code)
	require.Equal(t, 200, call(method, "/restart?seconds=0").code)
	require.Equal(t, 200, call(method, "/change").code)
	require.Equal(t, 200, call(method, "/reset").code)
	require.Equal(t, 200, call(http.MethodGet, "/healthz").code)
	require.Equal(t, 400, call(method, "/restart?seconds=-1").code)

	// an unknown configuration is the 400 of the description, answered without touching the target
	calls := target.starts()
	unknown := call(method, "/start?config=nope")
	require.Equal(t, 400, unknown.code)
	require.Equal(t, `{"status":"error","message":"Failed to start flagd: unknown configuration \"nope\""}`+"\n", unknown.body)
	require.Equal(t, calls, target.starts(), "an unknown configuration starts nothing")

	// a start that does not get ready is no answer of the description, and the one listed difference of /start
	require.Equal(t, 200, call(method, "/stop").code)
	target.set(func() { target.startFn = func(string) error { return io.ErrUnexpectedEOF } })
	require.Equal(t, 500, call(method, "/start?config=default").code)
	target.set(func() { target.startFn = nil })
	require.Equal(t, 200, call(method, "/start?config=default").code)

	calls = target.starts()

	// a method the description does not have is 405 with an Allow header, and does nothing
	for path, allow := range map[string]string{"/start": "GET, POST", "/stop": "GET, POST", "/restart": "GET, POST", "/change": "GET, POST", "/reset": "POST", "/healthz": "GET, HEAD"} {
		for _, other := range []string{http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodPatch, http.MethodPost, http.MethodHead, http.MethodOptions} {
			if strings.Contains(allow, other) {
				continue
			}
			req, err := http.NewRequest(other, base+path, nil)
			require.NoError(t, err)
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			resp.Body.Close()
			require.Equal(t, 405, resp.StatusCode, "%s %s", other, path)
			require.Equal(t, allow, resp.Header.Get("Allow"), "%s %s", other, path)
			c.check(t, other, path, reply{code: resp.StatusCode, ctype: resp.Header.Get("Content-Type")})
		}
	}
	require.Equal(t, calls, target.starts(), "a refused method starts nothing")

	// HEAD on /healthz is served (it is in Allow) and listed as an exception: 200 with the headers of the GET, no body
	head := call(http.MethodHead, "/healthz")
	require.Equal(t, 200, head.code)
	require.Equal(t, "application/json", head.ctype)
	require.Empty(t, head.body)

	// the one exception: the released Go test harness calls the four launchpad paths with GET
	for _, path := range []string{"/start?config=default", "/stop", "/start", "/restart?seconds=0", "/change"} {
		require.Equal(t, 200, call(http.MethodGet, path).code, "GET "+path)
	}
	require.Equal(t, 405, call(http.MethodGet, "/reset").code, "/reset follows the description strictly")
	require.Equal(t, 400, call(http.MethodGet, "/start?config=nope").code)
	health := call(http.MethodGet, "/healthz")
	require.Equal(t, `{"status":"ok"}`+"\n", health.body)

	// the failures
	require.Equal(t, 200, call(http.MethodPost, "/reset").code) // the baseline, so that one change is a change to reset
	require.Equal(t, 200, call(http.MethodPost, "/change").code)
	target.set(func() { target.loadErr = io.ErrUnexpectedEOF })
	require.Equal(t, 500, call(http.MethodPost, "/reset").code)
	require.Equal(t, 500, call(http.MethodPost, "/change").code)
	target.set(func() { target.loadErr = nil; target.stopErr = io.ErrClosedPipe })
	require.Equal(t, 500, call(http.MethodPost, "/stop").code)
	target.set(func() { target.stopErr = nil })
	require.Equal(t, 200, call(http.MethodPost, "/stop").code)

	// every listed difference of the relay testbed was exercised, so none of them is stale
	for _, d := range undescribed {
		if d.relay {
			require.True(t, c.seen["POST "+d.path+" "+http.StatusText(d.status)], "the difference %s was not answered", d.key())
		}
	}
}

// The check itself: it flags what the description lacks, and passes what it has and the listed differences.
func TestConformanceFlagsAnAnswerTheDescriptionLacks(t *testing.T) {
	c := newConformance(t)
	c.methods = true
	for _, tc := range []struct {
		name, method, path string
		answer             reply
		ok                 bool
	}{
		{"a method the description lacks answered 200", http.MethodPut, "/stop", reply{200, "application/json", `{}`}, false},
		{"described", http.MethodPost, "/stop", reply{200, "text/plain", "stopped"}, true},
		{"unlisted status", http.MethodPost, "/stop", reply{418, "application/json", `{}`}, false},
		{"an undescribed path", http.MethodPost, "/nope", reply{200, "application/json", `{}`}, false},
		{"health body", http.MethodGet, "/healthz", reply{200, "application/json", `{"status":"fine"}`}, false},
		{"health", http.MethodGet, "/healthz", reply{200, "application/json", `{"status":"ok"}`}, true},
		{"reset not implemented", http.MethodPost, "/reset", reply{501, "text/plain", "no"}, true},
		{"a listed difference", http.MethodPost, "/start?config=nope", reply{500, "application/json", `{"status":"error","message":"x"}`}, true},
		{"a listed difference with an html body", http.MethodPost, "/start", reply{500, "text/html", `<html>`}, false},
		{"a listed difference with the wrong shape", http.MethodPost, "/stop", reply{500, "application/json", `{"oops":1}`}, false},
		{"a text difference as json", http.MethodPost, "/change", reply{500, "application/json", `{"status":"error","message":"x"}`}, false},
		{"a text difference", http.MethodPost, "/change", reply{500, "text/plain; charset=utf-8", "Failed to toggle changing flag: x\n"}, true},
		{"GET on a launchpad path is the listed exception", http.MethodGet, "/stop", reply{200, "application/json", `{}`}, true},
		{"GET on /reset is not", http.MethodGet, "/reset", reply{200, "application/json", `{}`}, false},
		{"a method of its own answered 405", http.MethodPut, "/stop", reply{405, "text/plain; charset=utf-8", "Method Not Allowed\n"}, true},
		{"an unknown configuration answered 400", http.MethodPost, "/start?config=nope", reply{400, "application/json", `{"status":"error","message":"x"}`}, true},
		{"HEAD on /healthz is the listed exception", http.MethodHead, "/healthz", reply{200, "application/json", ""}, true},
		{"HEAD on /healthz answered 405", http.MethodHead, "/healthz", reply{405, "text/plain; charset=utf-8", ""}, false},
		{"HEAD on /healthz answered with a body", http.MethodHead, "/healthz", reply{200, "application/json", `{"status":"ok"}`}, false},
		{"an invalid request answered 200", http.MethodPost, "/restart?seconds=x", reply{200, "application/json", `{}`}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			problem, _ := c.verdict(tc.method, tc.path, tc.answer)
			require.Equal(t, tc.ok, problem == "", problem)
		})
	}
}
