package upgrade

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The flag configuration both flagds are started with, and the context the requests carry.
const flagsJSON = `{"flags":{
  "bool-flag":{"state":"ENABLED","variants":{"on":true,"off":false},"defaultVariant":"on"},
  "string-flag":{"state":"ENABLED","variants":{"a":"alpha","b":"beta"},"defaultVariant":"a",
    "targeting":{"if":[{"==":[{"var":"tier"},"gold"]},"b","a"]}},
  "int-flag":{"state":"ENABLED","variants":{"one":1,"two":2},"defaultVariant":"two"},
  "float-flag":{"state":"ENABLED","variants":{"pi":3.14,"e":2.72},"defaultVariant":"pi"},
  "object-flag":{"state":"ENABLED","variants":{"x":{"k":"v"},"y":{"k":"w"}},"defaultVariant":"x"},
  "disabled-flag":{"state":"DISABLED","variants":{"on":true},"defaultVariant":"on"}}}`

const requestContext = `"context":{"tier":"gold"}`

// startFile starts the image on the flag file and waits for readiness.
func startFile(t *testing.T, image string, extraArgs ...string) *run {
	t.Helper()
	args := append([]string{"start", "--uri", "file:/data/flags.json"}, extraArgs...)
	r := start(t, image, args, nil, map[string]string{"flags.json": flagsJSON})
	require.True(t, r.ready(60*time.Second), "%s did not become ready: %s", image, r.logs())
	return r
}

// A scenario runs against one image and returns what it saw.
type scenario func(t *testing.T, image string) Transcript

// The scenarios of the differential. Each is named for the flow of UC-009 it proves.
var scenarios = map[string]scenario{
	"version":              scenarioVersion,
	"unknown-scheme":       scenarioUnknownScheme,
	"deprecated-keepalive": scenarioDeprecatedKeepAlive,
	"invalid-port":         scenarioInvalidPort,
	"resolve":              scenarioResolve,
	"management":           scenarioManagement,
	"unreachable-source":   scenarioUnreachableSource,
	"no-staleness-default": scenarioNoStalenessDefault,
	"sigterm":              scenarioSigterm,
	"streams":              scenarioStreams,
	"source-http":          scenarioSourceHTTP,
	"source-grpc":          scenarioSourceGRPC,
	"source-fsnotify":      scenarioSourceFSNotify,
	"flagd-proxy":          scenarioFlagdProxy,
}

func scenarioVersion(t *testing.T, image string) Transcript {
	var tr Transcript
	for _, args := range [][]string{{"version"}, {"--help"}} {
		code, out := once(t, image, args, nil, nil)
		tr.add(strings.Join(args, " ")+"/exit-code", fmt.Sprint(code))
		tr.add(strings.Join(args, " ")+"/output", Identity(Text(out), expectedVersion(t, image))) // the commit and date differ by design; the version has to be the expected one
	}
	return tr
}

// A2: an unknown URI scheme ends flagd with the same exit code and the same first error line.
func scenarioUnknownScheme(t *testing.T, image string) Transcript {
	code, out := once(t, image, []string{"start", "--log-format", "json", "--uri", "nope://x"}, nil, nil)
	var tr Transcript
	tr.add("exit-code", fmt.Sprint(code))
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "nope://x") {
			tr.add("first-error-line", Text(stripJSONFields(line)))
			break
		}
	}
	return tr
}

// A port setting that is no integer in [0, 65535] ends flagd with the same exit code and the same error line, where
// flagd used to listen on an ephemeral port (upstream 3fa8064e).
func scenarioInvalidPort(t *testing.T, image string) Transcript {
	var tr Transcript
	for _, setting := range []string{"FLAGD_PORT=tcp://10.0.0.1:8015", "FLAGD_MANAGEMENT_PORT=abc", "FLAGD_OFREP_PORT=70000"} {
		name, value, _ := strings.Cut(setting, "=")
		code, out := once(t, image, []string{"start"}, map[string]string{name: value}, nil)
		tr.add(name+"/exit-code", fmt.Sprint(code))
		for _, line := range strings.Split(out, "\n") {
			if i := strings.Index(line, "invalid port value"); i >= 0 {
				tr.add(name+"/first-error-line", Text(line[i:]))
				break
			}
		}
	}
	return tr
}

// A3: the deprecated keepalive flags are accepted, with the same warning.
func scenarioDeprecatedKeepAlive(t *testing.T, image string) Transcript {
	r := startFile(t, image, "--log-format", "json", "--keep-alive-min-time", "10s", "--keep-alive-permit-without-stream")
	var tr Transcript
	for _, line := range strings.Split(r.logs(), "\n") {
		if strings.Contains(strings.ToLower(line), "keep-alive") || strings.Contains(strings.ToLower(line), "keepalive") {
			tr.add("warning", Text(stripJSONFields(line)))
		}
	}
	tr.add("ready", "true")
	return tr
}

// Main flow 1 to 7: every endpoint answers the same requests the same way.
func scenarioResolve(t *testing.T, image string) Transcript {
	r := startFile(t, image)
	var tr Transcript
	post := func(key, port, path, body string, header map[string]string) (http.Header, []byte) {
		status, h, b, err := r.do(http.MethodPost, port, path, body, header)
		require.NoError(t, err, key)
		tr.add(key+"/status", fmt.Sprint(status))
		tr.add(key+"/headers", Headers(h))
		tr.add(key+"/body", JSON(b))
		return h, b
	}

	types := map[string]string{"bool-flag": "Boolean", "string-flag": "String", "int-flag": "Int", "float-flag": "Float", "object-flag": "Object"}
	for _, flag := range []string{"bool-flag", "string-flag", "int-flag", "float-flag", "object-flag"} {
		body := fmt.Sprintf(`{"flagKey":%q,%s}`, flag, requestContext)
		post("connect-v1/"+flag, portEvaluation, "/flagd.evaluation.v1.Service/Resolve"+types[flag], body, nil)
		post("connect-v2/"+flag, portEvaluation, "/flagd.evaluation.v2.Service/Resolve"+types[flag], body, nil)
		post("connect-legacy/"+flag, portEvaluation, "/schema.v1.Service/Resolve"+types[flag], body, nil)
		post("ofrep/"+flag, portOFREP, "/ofrep/v1/evaluate/flags/"+flag, `{`+requestContext+`}`, nil)
	}
	post("connect-v1/missing", portEvaluation, "/flagd.evaluation.v1.Service/ResolveBoolean", `{"flagKey":"missing","context":{}}`, nil)
	post("connect-v1/disabled", portEvaluation, "/flagd.evaluation.v1.Service/ResolveBoolean", `{"flagKey":"disabled-flag","context":{}}`, nil)
	post("ofrep/missing", portOFREP, "/ofrep/v1/evaluate/flags/missing", `{"context":{}}`, nil)
	post("connect-v1/bulk", portEvaluation, "/flagd.evaluation.v1.Service/ResolveAll", `{`+requestContext+`}`, nil)

	// the deprecated services over gRPC, as the generated clients of old providers call them
	for _, service := range []string{"schema.v1.Service", "flagd.evaluation.v1.Service"} {
		g, err := r.grpcCallOn(portEvaluation, "/"+service+"/ResolveBoolean", stringField(1, "bool-flag"), 10*time.Second)
		require.NoError(t, err, service)
		tr.add("grpc-"+service+"/status", g.status)
		tr.add("grpc-"+service+"/messages", fmt.Sprintf("%x", g.messages))
	}

	h, _ := post("ofrep/bulk", portOFREP, "/ofrep/v1/evaluate/flags", `{`+requestContext+`}`, nil)
	if tag := h.Get("ETag"); tag != "" {
		status, _, _, err := r.do(http.MethodPost, portOFREP, "/ofrep/v1/evaluate/flags", `{`+requestContext+`}`, map[string]string{"If-None-Match": tag})
		require.NoError(t, err)
		tr.add("ofrep/bulk-conditional/status", fmt.Sprint(status))
	}

	status, sh, body, err := r.do(http.MethodPost, portSync, "/flagd.sync.v1.FlagSyncService/FetchAllFlags", `{}`, nil)
	require.NoError(t, err)
	tr.add("flag-sync/status", fmt.Sprint(status))
	tr.add("flag-sync/headers", Headers(sh))
	tr.add("flag-sync/body", JSON(body))
	return tr
}

// The management port: probes and the names of the metrics.
func scenarioManagement(t *testing.T, image string) Transcript {
	r := startFile(t, image)
	// give the metrics something to count
	for i := 0; i < 3; i++ {
		_, _, _, err := r.do(http.MethodPost, portEvaluation, "/flagd.evaluation.v1.Service/ResolveBoolean", `{"flagKey":"bool-flag","context":{}}`, nil)
		require.NoError(t, err)
	}
	var tr Transcript
	for _, path := range []string{"/livez", "/readyz", "/healthz", "/nope"} {
		status, _, err := r.get(portManagement, path, nil)
		require.NoError(t, err)
		tr.add("probe"+path, fmt.Sprint(status))
	}
	status, _, body, err := r.do(http.MethodGet, portManagement, "/metrics", "", nil)
	require.NoError(t, err)
	tr.add("metrics/status", fmt.Sprint(status))
	tr.add("metrics/series", strings.Join(MetricSeries(ServiceVersion(string(body), expectedVersion(t, image))), "\n"))
	return tr
}

// A4: a source that cannot be reached. The behaviour is the accepted #78 item: a failed first fetch no longer exits.
func scenarioUnreachableSource(t *testing.T, image string) Transcript {
	r := start(t, image, []string{"start", "--uri", "http://127.0.0.1:1/flags.json"}, nil, nil)
	var tr Transcript
	if code, exited := r.exited(15 * time.Second); exited {
		tr.add("exited", "true")
		tr.add("exit-code", fmt.Sprint(code))
		return tr
	}
	tr.add("exited", "false")
	tr.add("ready", fmt.Sprint(r.ready(2*time.Second)))
	return tr
}

// BR-008: with no staleAfter setting, readiness does not lapse however long the source stays quiet.
func scenarioNoStalenessDefault(t *testing.T, image string) Transcript {
	r := startFile(t, image)
	time.Sleep(5 * time.Second)
	status, _, err := r.get(portManagement, "/readyz", nil)
	require.NoError(t, err)
	var tr Transcript
	tr.add("readyz-after-quiet", fmt.Sprint(status))
	return tr
}

// SIGTERM: flagd exits with the same code within a bounded time. The streams' shutdown differences are #78's.
func scenarioSigterm(t *testing.T, image string) Transcript {
	r := startFile(t, image)
	began := time.Now()
	code, exited := r.stop(30 * time.Second)
	var tr Transcript
	tr.add("exited", fmt.Sprint(exited))
	tr.add("exit-code", fmt.Sprint(code))
	tr.add("within-10s", fmt.Sprint(time.Since(began) < 10*time.Second))
	return tr
}

// The event streams, schema.v1 included: the first messages each sends, in the order they arrive. The OFREP event stream is
// subscribed on the channel of an empty selector.
func scenarioStreams(t *testing.T, image string) Transcript {
	r := startFile(t, image)
	var tr Transcript
	connect := map[string]string{"Content-Type": "application/connect+json", "Connect-Protocol-Version": "1"}
	for _, c := range []struct{ name, port, path string }{
		{"evaluation-v1", portEvaluation, "/flagd.evaluation.v1.Service/EventStream"},
		{"evaluation-v2", portEvaluation, "/flagd.evaluation.v2.Service/EventStream"},
		{"evaluation-schema-v1", portEvaluation, "/schema.v1.Service/EventStream"},
		{"sync", portSync, "/flagd.sync.v1.FlagSyncService/SyncFlags"},
	} {
		status, h, body, err := r.stream(http.MethodPost, c.port, c.path, frame(`{}`), connect, 3*time.Second)
		require.NoError(t, err, c.name)
		tr.add(c.name+"/status", fmt.Sprint(status))
		tr.add(c.name+"/headers", Headers(h))
		messages := frames(body)
		require.NotEmpty(t, messages, "%s: %s sent no message", image, c.name)
		tr.add(c.name+"/messages", strings.Join(messages, "\n"))
	}
	status, h, body, err := r.stream(http.MethodGet, portOFREP, "/ofrep/v1/sse", nil, map[string]string{"Accept": "text/event-stream"}, 3*time.Second)
	require.NoError(t, err)
	tr.add("ofrep-sse/status", fmt.Sprint(status))
	tr.add("ofrep-sse/headers", Headers(h))
	tr.add("ofrep-sse/events", Text(string(body)))
	return tr
}

// resolveBool asks the evaluation endpoint for bool-flag and returns the status and the JSON of the answer.
func resolveBool(t *testing.T, r *run) string {
	t.Helper()
	status, _, body, err := r.do(http.MethodPost, portEvaluation, "/flagd.evaluation.v1.Service/ResolveBoolean", `{"flagKey":"bool-flag","context":{}}`, nil)
	require.NoError(t, err)
	return fmt.Sprint(status) + " " + JSON(body)
}

// The file source with the other file watch (the default outside Kubernetes is fileinfo): the flags are served, and a
// change of the file is picked up.
func scenarioSourceFSNotify(t *testing.T, image string) Transcript {
	r := start(t, image, []string{"start", "--sources", `[{"uri":"/data/flags.json","provider":"fsnotify"}]`}, nil, map[string]string{"flags.json": flagsJSON})
	require.True(t, r.ready(60*time.Second), "%s did not become ready: %s", image, r.logs())
	var tr Transcript
	before := resolveBool(t, r)
	tr.add("before-change", before)
	was := `"bool-flag":{"state":"ENABLED","variants":{"on":true,"off":false},"defaultVariant":"on"}`
	changed := strings.Replace(flagsJSON, was, strings.Replace(was, `"defaultVariant":"on"`, `"defaultVariant":"off"`, 1), 1)
	require.NotEqual(t, flagsJSON, changed)
	require.NoError(t, os.WriteFile(filepath.Join(r.dir, "flags.json"), []byte(changed), 0o644))
	after := before
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline) && after == before; {
		time.Sleep(200 * time.Millisecond)
		after = resolveBool(t, r)
	}
	tr.add("after-change", after)
	return tr
}

// flagsServer serves the flag file over HTTP on every interface, so that a container reaches it as
// host.docker.internal.
func flagsServer(t *testing.T) (port int) {
	t.Helper()
	listener, err := net.Listen("tcp", "0.0.0.0:0")
	require.NoError(t, err)
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(flagsJSON))
	})}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return listener.Addr().(*net.TCPAddr).Port
}

var hostGateway = []string{"--add-host=host.docker.internal:host-gateway"}

// An http:// source that delivers.
func scenarioSourceHTTP(t *testing.T, image string) Transcript {
	port := flagsServer(t)
	r := startWith(t, image, []string{"start", "--uri", fmt.Sprintf("http://host.docker.internal:%d/flags.json", port)}, nil, nil, hostGateway)
	require.True(t, r.ready(60*time.Second), "%s did not become ready: %s", image, r.logs())
	var tr Transcript
	tr.add("resolve", resolveBool(t, r))
	return tr
}

// A grpc:// source: this image serves the flags from a file, and a second container syncs them from the first one's
// flag sync port, over the docker network.
func scenarioSourceGRPC(t *testing.T, image string) Transcript {
	// Containers reach each other by address only on a network that gives them one; rootless podman's default
	// (pasta) gives none, so a podman run puts both on a network of its own. Docker's default bridge does.
	var network []string
	if engine != "docker" {
		name := fmt.Sprintf("flagd-upgrade-%d", time.Now().UnixNano())
		out, err := docker(context.Background(), "network", "create", name)
		require.NoError(t, err, out)
		t.Cleanup(func() { _, _ = docker(context.Background(), "network", "rm", "-f", name) })
		network = []string{"--network", name}
	}
	upstream := startWith(t, image, []string{"start", "--uri", "file:/data/flags.json"}, nil, map[string]string{"flags.json": flagsJSON}, network)
	require.True(t, upstream.ready(60*time.Second), "%s did not become ready: %s", image, upstream.logs())
	ip, err := docker(context.Background(), "inspect", "-f", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}", upstream.id)
	require.NoError(t, err, ip)
	require.NotEmpty(t, ip)
	r := startWith(t, image, []string{"start", "--uri", "grpc://" + ip + ":" + portSync}, nil, nil, network)
	require.True(t, r.ready(60*time.Second), "%s did not become ready: %s", image, r.logs())
	var tr Transcript
	tr.add("resolve", resolveBool(t, r))
	return tr
}

// stripJSONFields removes the fields of a JSON log line that differ between two runs (the time and the caller).
func stripJSONFields(line string) string {
	for _, field := range []string{`"ts":`, `"caller":`} {
		if i := strings.Index(line, field); i >= 0 {
			rest := line[i+len(field):]
			end := strings.IndexAny(rest, ",}")
			if end < 0 {
				end = len(rest)
			}
			line = line[:i] + line[i+len(field)+end:]
		}
	}
	return line
}

// TestUpgrade runs every scenario against the pinned flagd release and the flagd-full the Builder made, and fails on a difference
// that accepted.yaml does not list.
func TestUpgrade(t *testing.T) {
	baseline, candidate := images(t)
	accepted, err := LoadAccepted("accepted.yaml")
	require.NoError(t, err)

	ran := 0
	for name, run := range scenarios {
		t.Run(name, func(t *testing.T) {
			ran++
			before := run(t, baseline)
			after := run(t, candidate)
			require.NotEmpty(t, before, "the baseline observed nothing")
			for _, d := range diff(name, before, after) {
				if entry, ok := accepted.Allows(d); ok {
					t.Logf("accepted (%s %q): %s/%s\n  baseline:  %s\n  candidate: %s", entry.Kind, entry.Item, d.Scenario, d.Key, d.Baseline, d.Candidate)
					continue
				}
				t.Errorf("%s/%s differs\n%s", d.Scenario, d.Key, d.describe())
			}
		})
	}
	if ran == len(scenarios) {
		for _, o := range accepted.Unfired() {
			t.Errorf("accepted.yaml accepts %s/%s (%s -> %s), but no such difference was observed: remove the observation",
				o.Scenario, o.Key, o.Baseline, o.Candidate)
		}
	}
}

// freePorts returns a free host port for each of flagd's ports, which the containers of a test then publish on.
func freePorts(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, p := range []string{portEvaluation, portManagement, portSync, portOFREP} {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		out[p] = fmt.Sprint(l.Addr().(*net.TCPAddr).Port)
		require.NoError(t, l.Close())
	}
	return out
}

// phaseStats is what the client of TestRollback saw while one container ran: the distinct consecutive values it was
// told, and how many requests were refused or answered with a status other than 200.
type phaseStats struct {
	values  []string
	ok      int
	refused int
	bad     int
}

// portTaken matches the errors of a container that cannot publish a port another process took in the meantime.
var portTaken = regexp.MustCompile(`port is already allocated|address already in use`)

// TestRollback is A5: the Operator runs the release, upgrades to flagd-full, changes a flag while it runs, and rolls
// back to the release, all on the same flag file, the same start command and the same published ports, while a client
// keeps asking for a flag. Each container must answer the client at least once; the release serves the flag file as it
// was changed while flagd-full ran, everything else as before the upgrade, and the client sees the change once and
// never goes back.
func TestRollback(t *testing.T) {
	baseline, candidate := images(t)
	dir := t.TempDir()
	flags := filepath.Join(dir, "flags.json")
	require.NoError(t, os.WriteFile(flags, []byte(flagsJSON), 0o644))
	require.NoError(t, os.Chmod(dir, 0o755))
	ports := freePorts(t)
	args := []string{"start", "--uri", "file:/data/flags.json"}

	var (
		mu     sync.Mutex
		phase  string
		phases = map[string]*phaseStats{}
	)
	setPhase := func(name string) {
		mu.Lock()
		defer mu.Unlock()
		phase = name
		phases[name] = &phaseStats{}
	}
	stats := func(name string) phaseStats {
		mu.Lock()
		defer mu.Unlock()
		return *phases[name]
	}
	// another process of this machine can take a port between two containers: once more, then the failure shows
	up := func(name, image string) *run {
		setPhase(name)
		for attempt := 1; ; attempt++ {
			r, err := tryStartOn(t, image, args, nil, dir, nil, ports)
			if err == nil {
				require.True(t, r.ready(60*time.Second), "%s did not become ready: %s", image, r.logs())
				return r
			}
			require.True(t, attempt < 2 && portTaken.MatchString(err.Error()), "%s did not start: %v", image, err)
			time.Sleep(2 * time.Second)
			if name == "release" {
				ports = freePorts(t) // nothing runs on the ports yet
			}
		}
	}
	// answers is what a client of the evaluation endpoint gets for every flag type but the one that changes
	answers := func(r *run) map[string]string {
		out := map[string]string{}
		for flag, kind := range map[string]string{"string-flag": "String", "int-flag": "Int", "float-flag": "Float", "object-flag": "Object", "disabled-flag": "Boolean"} {
			status, _, body, err := r.do(http.MethodPost, portEvaluation, "/flagd.evaluation.v1.Service/Resolve"+kind, fmt.Sprintf(`{"flagKey":%q,%s}`, flag, requestContext), nil)
			require.NoError(t, err, flag)
			out[flag] = fmt.Sprint(status) + " " + JSON(body)
		}
		return out
	}
	waitClient := func(name string, enough func(phaseStats) bool, what string) {
		t.Helper()
		require.Eventually(t, func() bool { return enough(stats(name)) }, 20*time.Second, 50*time.Millisecond, "the client %s in phase %s: %+v", what, name, stats(name))
	}

	// the client asks for bool-flag on the same address through every switch; it starts once the release is up
	stopClient := make(chan struct{})
	done := make(chan struct{})
	startClient := func() {
		go func() {
			defer close(done)
			client := &http.Client{Timeout: 2 * time.Second}
			url := "http://127.0.0.1:" + ports[portEvaluation] + "/flagd.evaluation.v1.Service/ResolveBoolean"
			for {
				select {
				case <-stopClient:
					return
				case <-time.After(50 * time.Millisecond):
				}
				resp, err := client.Post(url, "application/json", strings.NewReader(`{"flagKey":"bool-flag","context":{}}`))
				var body []byte
				status := 0
				if err == nil {
					body, _ = io.ReadAll(resp.Body)
					resp.Body.Close()
					status = resp.StatusCode
				}
				mu.Lock()
				s := phases[phase]
				switch {
				case err != nil:
					s.refused++
				case status != http.StatusOK:
					s.bad++
				default:
					s.ok++
					value := "true"
					if strings.Contains(string(body), `"value":false`) {
						value = "false"
					}
					if len(s.values) == 0 || s.values[len(s.values)-1] != value {
						s.values = append(s.values, value)
					}
				}
				mu.Unlock()
			}
		}()
	}
	clientStarted := false
	defer func() {
		if clientStarted {
			close(stopClient)
			<-done
		}
	}()

	// before the upgrade: the release, and the client gets its first answer from it
	release := up("release", baseline)
	startClient()
	clientStarted = true
	waitClient("release", func(s phaseStats) bool { return s.ok > 0 }, "got no answer from the release")
	before := answers(release)
	_, _ = release.stop(30 * time.Second)

	// the upgrade: flagd-full on the same file and ports; the client is answered, then a flag changes while it runs
	full := up("full", candidate)
	waitClient("full", func(s phaseStats) bool { return s.ok > 0 }, "got no answer from flagd-full")
	require.Equal(t, before, answers(full), "flagd-full answers what the release answered")
	changed := strings.Replace(flagsJSON, `"defaultVariant":"on"},`, `"defaultVariant":"off"},`, 1)
	require.NotEqual(t, flagsJSON, changed)
	require.NoError(t, os.WriteFile(flags, []byte(changed), 0o644))
	waitClient("full", func(s phaseStats) bool { return len(s.values) > 0 && s.values[len(s.values)-1] == "false" }, "never saw the change on flagd-full")
	_, _ = full.stop(30 * time.Second)

	// the rollback: the release on the file as it was changed, and the client is answered by it
	again := up("release-again", baseline)
	waitClient("release-again", func(s phaseStats) bool { return s.ok > 0 }, "got no answer from the rolled-back release")
	require.Equal(t, before, answers(again), "after the rollback the release answers what it answered before the upgrade")
	_, _, body, err := again.do(http.MethodPost, portEvaluation, "/flagd.evaluation.v1.Service/ResolveBoolean", `{"flagKey":"bool-flag","context":{}}`, nil)
	require.NoError(t, err)
	require.Contains(t, string(body), `"value":false`, "the release serves the flag file as it was changed while flagd-full ran")
	time.Sleep(500 * time.Millisecond) // a few more answers of the rolled-back release

	// what the client saw, container by container: the change once and never back, and no answer but 200 with a bounded
	// number of refused requests while a container started
	want := map[string][]string{"release": {"true"}, "full": {"true", "false"}, "release-again": {"false"}}
	for _, name := range []string{"release", "full", "release-again"} {
		s := stats(name)
		require.Equal(t, want[name], s.values, "what the client was told in phase %s: %+v", name, s)
		require.Zero(t, s.bad, "answers other than 200 in phase %s", name)
		require.LessOrEqual(t, s.refused, 200, "refused requests in phase %s", name)
	}
}
