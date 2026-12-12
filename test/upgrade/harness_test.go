package upgrade

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The baseline is a released flagd, pinned by tag and digest in baseline/<module>/Dockerfile, which dependabot bumps
// (.github/dependabot.yml). The candidate is built from this working tree with the module's own build.Dockerfile and
// these build arguments.
var buildArgs = []string{"VERSION=v0.0.0-upgrade", "COMMIT=0000000", "DATE=2026-01-01T00:00:00Z"}

// expectedVersion is the version the image has to report: the tag of the pinned release for a baseline, the build
// argument of the test for a candidate.
func expectedVersion(t *testing.T, image string) string {
	t.Helper()
	if strings.HasSuffix(image, "-candidate") {
		for _, a := range buildArgs {
			if v, ok := strings.CutPrefix(a, "VERSION="); ok {
				return v
			}
		}
		t.Fatal("buildArgs has no VERSION")
	}
	module := "flagd"
	if strings.HasPrefix(image, "flagd-proxy") {
		module = "flagd-proxy"
	}
	data, err := os.ReadFile(filepath.Join(repoRoot(t), "test", "upgrade", "baseline", module, "Dockerfile"))
	require.NoError(t, err)
	m := regexp.MustCompile(`(?m)^FROM \S+:(v[^@\s]+)@sha256:`).FindSubmatch(data)
	require.NotNil(t, m, "the baseline Dockerfile pins no tag")
	return string(m[1])
}

// The ports flagd listens on by default.
const (
	portEvaluation = "8013"
	portManagement = "8014"
	portSync       = "8015"
	portOFREP      = "8016"
)

var (
	buildOnce sync.Once
	buildErr  error
)

// repoRoot is the root of this repository.
func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", ".."))
	require.NoError(t, err)
	return dir
}

// engine is the container engine binary: CONTAINER_ENGINE, docker by default.
var engine = func() string {
	if e := strings.TrimSpace(os.Getenv("CONTAINER_ENGINE")); e != "" {
		return e
	}
	return "docker"
}()

// docker runs the container engine, which is docker unless CONTAINER_ENGINE names another.
func docker(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, engine, args...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return strings.TrimSpace(out.String()), err
}

// images builds the baseline and the candidate once per run and returns their tags.
func images(t *testing.T) (baseline, candidate string) {
	t.Helper()
	if os.Getenv("UPGRADE_TEST") == "" {
		t.Skip("the upgrade differential needs a container engine; make upgrade-test sets UPGRADE_TEST")
	}
	buildOnce.Do(func() { buildErr = buildPair(t, "flagd", "flagd-upgrade-baseline", "flagd-upgrade-candidate") })
	require.NoError(t, buildErr)
	return "flagd-upgrade-baseline", "flagd-upgrade-candidate"
}

var (
	proxyBuildOnce sync.Once
	proxyBuildErr  error
)

// proxyImages builds the baseline and the candidate flagd-proxy once per run and returns the tags of the one that
// belongs to the flagd image given.
func proxyImages(t *testing.T, flagdImage string) string {
	t.Helper()
	proxyBuildOnce.Do(func() {
		proxyBuildErr = buildPair(t, "flagd-proxy", "flagd-proxy-upgrade-baseline", "flagd-proxy-upgrade-candidate")
	})
	require.NoError(t, proxyBuildErr)
	if flagdImage == "flagd-upgrade-baseline" {
		return "flagd-proxy-upgrade-baseline"
	}
	return "flagd-proxy-upgrade-candidate"
}

// buildPair builds the baseline image of module from its pinned release (baseline/<module>/Dockerfile) and the
// candidate image from this tree (the module's build.Dockerfile).
func buildPair(t *testing.T, module, baselineTag, candidateTag string) error {
	t.Helper()
	root := repoRoot(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Minute)
	defer cancel()

	pin := filepath.Join(root, "test", "upgrade", "baseline", module)
	if err := buildWithRetry(ctx, []string{"build", "--progress=plain", "-f", filepath.Join(pin, "Dockerfile"), "-t", baselineTag, pin}); err != nil {
		return fmt.Errorf("pulling the released %s as %s: %w", module, baselineTag, err)
	}
	args := []string{"build", "--progress=plain", "-f", filepath.Join(root, module, "build.Dockerfile"), "-t", candidateTag}
	for _, a := range buildArgs {
		args = append(args, "--build-arg", a)
	}
	if err := buildWithRetry(ctx, append(args, root)); err != nil {
		return fmt.Errorf("building %s: %w", candidateTag, err)
	}
	return nil
}

// transient matches the output of a build that failed because the module proxy or the network dropped a request.
var transient = regexp.MustCompile(`stream error|INTERNAL_ERROR|i/o timeout|TLS handshake|connection reset|error reading from server: EOF|no such host|proxy\.golang\.org\S*: 5\d\d `)

// buildLogLines is how much of a failed build's --progress=plain output its error keeps: the failing step and its
// error are at the end.
const buildLogLines = 40

// tail returns the last n lines of s.
func tail(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= n {
		return s
	}
	return fmt.Sprintf("[%d earlier lines of the build log left out]\n%s", len(lines)-n, strings.Join(lines[len(lines)-n:], "\n"))
}

// buildWithRetry runs docker build, up to three times when a build fails on the network (see transient): the build
// downloads modules, and the baseline's Dockerfile is upstream's, with no retry of its own. Another failure, such as a
// compile error, returns at once. Only the error keeps the build's output, its last buildLogLines lines.
func buildWithRetry(ctx context.Context, args []string) error {
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		out, buildErr := docker(ctx, args...)
		if buildErr == nil {
			return nil
		}
		err = fmt.Errorf("%w: %s", buildErr, tail(out, buildLogLines))
		if !transient.MatchString(out) {
			return err
		}
		fmt.Printf("docker build failed on the network, attempt %d of 3: %v\n", attempt, err)
	}
	return err
}

// TestMain removes the images the run built, so that they do not stay on the machine.
func TestMain(m *testing.M) {
	code := m.Run()
	if os.Getenv("UPGRADE_TEST") != "" {
		_, _ = docker(context.Background(), "rmi", "-f", "flagd-upgrade-baseline", "flagd-upgrade-candidate",
			"flagd-proxy-upgrade-baseline", "flagd-proxy-upgrade-candidate")
	}
	os.Exit(code)
}

// run is a flagd container.
type run struct {
	t     *testing.T
	id    string
	dir   string            // the host directory mounted at /data
	ports map[string]string // container port -> 127.0.0.1:<mapped>
}

// start runs the image with the arguments, the environment and the files (name -> content, mounted read-only under
// /data), and publishes flagd's four ports on ephemeral host ports.
func start(t *testing.T, image string, args []string, env map[string]string, files map[string]string) *run {
	t.Helper()
	return startWith(t, image, args, env, files, nil)
}

// startWith is start with more arguments for docker run.
func startWith(t *testing.T, image string, args []string, env map[string]string, files map[string]string, dockerFlags []string) *run {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644))
	}
	require.NoError(t, os.Chmod(dir, 0o755))
	return startOn(t, image, args, env, dir, dockerFlags, nil)
}

// startOn is startWith on a directory the caller keeps across containers, and with the host ports given (container
// port -> host port) instead of ephemeral ones.
func startOn(t *testing.T, image string, args []string, env map[string]string, dir string, dockerFlags []string, hostPorts map[string]string) *run {
	t.Helper()
	r, err := tryStartOn(t, image, args, env, dir, dockerFlags, hostPorts)
	require.NoError(t, err)
	return r
}

// tryStartOn is startOn that returns the error of docker run, for a caller that retries.
func tryStartOn(t *testing.T, image string, args []string, env map[string]string, dir string, dockerFlags []string, hostPorts map[string]string) (*run, error) {
	t.Helper()
	dockerArgs := []string{"run", "-d", "-v", dir + ":/data:ro,z"}
	dockerArgs = append(dockerArgs, dockerFlags...)
	for _, p := range []string{portEvaluation, portManagement, portSync, portOFREP} {
		dockerArgs = append(dockerArgs, "-p", "127.0.0.1:"+hostPorts[p]+":"+p)
	}
	for k, v := range env {
		dockerArgs = append(dockerArgs, "-e", k+"="+v)
	}
	dockerArgs = append(append(dockerArgs, image), args...)
	id, err := docker(context.Background(), dockerArgs...)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, id)
	}
	r := &run{t: t, id: id, dir: dir, ports: map[string]string{}}
	t.Cleanup(func() { _, _ = docker(context.Background(), "rm", "-f", id) })
	return r, nil
}

// mapPorts reads the host ports once the container is running.
func (r *run) mapPorts() {
	r.t.Helper()
	for _, p := range []string{portEvaluation, portManagement, portSync, portOFREP} {
		out, err := docker(context.Background(), "port", r.id, p+"/tcp")
		require.NoError(r.t, err, out)
		r.ports[p] = strings.Split(out, "\n")[0]
	}
}

// ready waits for /readyz to answer 200, and reports whether it did within the time.
func (r *run) ready(within time.Duration) bool {
	r.t.Helper()
	r.mapPorts()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if status, _, err := r.get(portManagement, "/readyz", nil); err == nil && status == http.StatusOK {
			return true
		}
		time.Sleep(100 * time.Millisecond)
	}
	return false
}

func (r *run) get(port, path string, header map[string]string) (int, http.Header, error) {
	status, h, _, err := r.do(http.MethodGet, port, path, "", header)
	return status, h, err
}

// do sends one request to a published port and returns the status, the headers and the body.
func (r *run) do(method, port, path, body string, header map[string]string) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(context.Background(), method, "http://"+r.ports[port]+path, strings.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	client := &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, data, err
}

// stream sends one request and reads what the server sends back for the time given, as the status, the headers and the
// body read so far. A Connect streaming call sends the body as one frame and gets frames back; see frames.
func (r *run) stream(method, port, path string, body []byte, header map[string]string, within time.Duration) (int, http.Header, []byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://"+r.ports[port]+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body) // ends at the deadline, with what arrived until then
	return resp.StatusCode, resp.Header, data, nil
}

// frame wraps a JSON message in a Connect streaming envelope.
func frame(message string) []byte {
	out := make([]byte, 5, 5+len(message))
	binary.BigEndian.PutUint32(out[1:], uint32(len(message)))
	return append(out, message...)
}

// frames renders the messages of a Connect streaming response, one normalized line each.
func frames(data []byte) []string {
	var out []string
	for len(data) >= 5 {
		n := int(binary.BigEndian.Uint32(data[1:5]))
		if len(data) < 5+n {
			break
		}
		out = append(out, fmt.Sprintf("flags=%d %s", data[0], JSON(data[5:5+n])))
		data = data[5+n:]
	}
	return out
}

// logs returns what the container wrote to stdout and stderr.
func (r *run) logs() string {
	out, _ := docker(context.Background(), "logs", r.id)
	return out
}

// exited waits for the container to exit and returns its exit code.
func (r *run) exited(within time.Duration) (int, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	out, err := docker(ctx, "wait", r.id)
	if err != nil {
		return 0, false
	}
	var code int
	_, _ = fmt.Sscanf(out, "%d", &code)
	return code, true
}

// stop sends SIGTERM and waits for the exit.
func (r *run) stop(within time.Duration) (int, bool) {
	_, _ = docker(context.Background(), "kill", "--signal", "SIGTERM", r.id)
	return r.exited(within)
}

// once runs the image to completion with these arguments and returns the exit code and the output (stdout and
// stderr together, as a terminal shows them).
func once(t *testing.T, image string, args []string, env map[string]string, files map[string]string) (int, string) {
	t.Helper()
	r := start(t, image, args, env, files)
	code, ok := r.exited(60 * time.Second)
	require.True(t, ok, "%s %v did not exit", image, args)
	return code, r.logs()
}

// Observation is one thing a scenario saw, under a name that is the same for both flagds.
type Observation struct{ Key, Value string }

// Transcript is what one flagd showed in a scenario.
type Transcript []Observation

func (tr *Transcript) add(key, value string) { *tr = append(*tr, Observation{key, value}) }

// diff compares two transcripts observation by observation.
func diff(scenario string, baseline, candidate Transcript) []Difference {
	b, c := map[string]string{}, map[string]string{}
	var keys []string
	for _, o := range baseline {
		if _, seen := b[o.Key]; !seen {
			keys = append(keys, o.Key)
		}
		b[o.Key] = o.Value
	}
	for _, o := range candidate {
		if _, seen := b[o.Key]; !seen {
			if _, seenC := c[o.Key]; !seenC {
				keys = append(keys, o.Key)
			}
		}
		c[o.Key] = o.Value
	}
	var out []Difference
	for _, k := range keys {
		bv, bok := b[k]
		cv, cok := c[k]
		switch {
		case !bok:
			bv = "<not observed>"
		case !cok:
			cv = "<not observed>"
		}
		if bv != cv {
			out = append(out, Difference{scenario, k, bv, cv})
		}
	}
	return out
}

// describe renders what the two flagds showed. Of a value with several lines it shows only the lines that the other
// flagd's value lacks.
func (d Difference) describe() string {
	if !strings.Contains(d.Baseline, "\n") && !strings.Contains(d.Candidate, "\n") {
		return fmt.Sprintf("  baseline:  %s\n  candidate: %s", d.Baseline, d.Candidate)
	}
	lines := func(s string) map[string]bool {
		set := map[string]bool{}
		for _, l := range strings.Split(s, "\n") {
			set[l] = true
		}
		return set
	}
	b, c := lines(d.Baseline), lines(d.Candidate)
	var out []string
	for _, l := range strings.Split(d.Baseline, "\n") {
		if !c[l] {
			out = append(out, "  - baseline:  "+l)
		}
	}
	for _, l := range strings.Split(d.Candidate, "\n") {
		if !b[l] {
			out = append(out, "  + candidate: "+l)
		}
	}
	return strings.Join(out, "\n")
}
