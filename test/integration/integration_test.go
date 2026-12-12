package integration_test

import (
	"context"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	flagd "github.com/open-feature/go-sdk-contrib/providers/flagd/pkg"
	"github.com/open-feature/go-sdk-contrib/tests/flagd/v2/testframework"
	"github.com/testcontainers/testcontainers-go"
)

func getGitCommitNative() string {
	repo, err := git.PlainOpen(".")
	if err != nil {
		return "no-git-repo"
	}

	ref, err := repo.Head()
	if err != nil {
		return "no-head"
	}

	hash := ref.Hash().String()
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

func getPlatform() string {
	switch runtime.GOARCH {
	case "amd64":
		return "linux/amd64"
	case "arm64":
		return "linux/arm64"
	default:
		return "linux/amd64" // Always return a valid platform
	}
}

// The Gherkin tag expressions of the two suites; TestTagSelectionMatchesBranchPoint pins them.
// The evaluator-testkit module reads this file, scenario_floor_test.go, testbed-suites.sh and the Makefile and fails when a tag
// in them is in no feature file of the pinned test-harness (#346); a new expression keeps its tags in a const named *Tags.
// The in-process suite also excludes @resolve: the in-process provider (flagd Go provider v0.8.0) evaluates flags with its own
// embedded evaluator, which does not know the resolve operator yet; the testbed says to exclude the tag until the provider does.
// The RPC suite runs those scenarios, because flagd evaluates them.
const (
	rpcTags       = "@rpc && ~@unixsocket && ~@targetURI && ~@sync && ~@metadata && ~@grace && ~@events && ~@customCert && ~@reconnect && ~@caching && ~@forbidden && ~@fractional-v1 && ~@fractional-v2 && ~@deprecated"
	inProcessTags = "@in-process && ~@unixsocket && ~@metadata && ~@contextEnrichment && ~@customCert && ~@forbidden && ~@sync-port && ~@sync-payload && ~@resolve && ~@fractional-v1 && ~@fractional-v2 && ~@deprecated"
)

// rpcOutageTags is rpcTags with the scenarios that stop and restart the testbed (@reconnect, @events and @grace) included.
// TESTBED_RPC_OUTAGES=true selects it for the gated testbed-rpc-outages job (UC-022 Q16); the default tags stay as they are.
const rpcOutageTags = "@rpc && ~@unixsocket && ~@targetURI && ~@sync && ~@metadata && ~@customCert && ~@caching && ~@forbidden && ~@fractional-v1 && ~@fractional-v2 && ~@deprecated"

// testbedImageEnv names a testbed image, as name:tag, to run the suites against. When it is unset, TestMain builds
// flagd from this checkout into the upstream testbed image, as it always has (UC-022 Q14).
const testbedImageEnv = "FLAGD_TESTBED_IMAGE"

// testbedImage is the image and the tag the suites run against.
func testbedImage() (image, tag string) {
	if named := os.Getenv(testbedImageEnv); named != "" {
		if i := strings.LastIndex(named, ":"); i > strings.LastIndex(named, "/") {
			return named[:i], named[i+1:]
		}
		return named, "latest"
	}
	return "local-testbed-image", getGitCommitNative()
}

// engine is the container engine binary: CONTAINER_ENGINE, docker by default.
var engine = func() string {
	if e := strings.TrimSpace(os.Getenv("CONTAINER_ENGINE")); e != "" {
		return e
	}
	return "docker"
}()

// useEngineSocket points testcontainers at the engine's API socket when the engine is not docker, which it does not
// find on its own. Without one listening, it starts the engine's API service for the run and returns the stop function.
func useEngineSocket() (stop func(), err error) {
	stop = func() {}
	if engine == "docker" || os.Getenv("DOCKER_HOST") != "" {
		return stop, nil
	}
	out, err := exec.Command(engine, "info", "--format", "{{.Host.RemoteSocket.Path}}").Output()
	if err != nil {
		return stop, fmt.Errorf("%s info: %w", engine, err)
	}
	socket := strings.TrimPrefix(strings.TrimSpace(string(out)), "unix://")
	if socket == "" {
		return stop, fmt.Errorf("%s reports no API socket; set DOCKER_HOST", engine)
	}
	if c, derr := net.Dial("unix", socket); derr == nil {
		c.Close()
	} else {
		dir, merr := os.MkdirTemp("", "engine-socket")
		if merr != nil {
			return stop, merr
		}
		socket = filepath.Join(dir, "engine.sock")
		svc := exec.Command(engine, "system", "service", "--time", "0", "unix://"+socket)
		if err := svc.Start(); err != nil {
			return stop, fmt.Errorf("starting the %s API service: %w", engine, err)
		}
		stop = func() { _ = svc.Process.Kill(); _ = svc.Wait(); _ = os.RemoveAll(dir) }
		up := false
		for i := 0; i < 100 && !up; i++ {
			if c, derr := net.Dial("unix", socket); derr == nil {
				c.Close()
				up = true
			} else {
				time.Sleep(100 * time.Millisecond)
			}
		}
		if !up {
			stop()
			return func() {}, fmt.Errorf("the %s API service did not listen on %s within 10 s", engine, socket)
		}
	}
	os.Setenv("DOCKER_HOST", "unix://"+socket)
	// The reaper container mounts the socket into itself, which rootless podman does not allow without configuration.
	os.Setenv("TESTCONTAINERS_RYUK_DISABLED", "true")
	return stop, nil
}

func TestMain(m *testing.M) {
	flag.Parse()

	stop, err := useEngineSocket()
	if err != nil {
		panic(fmt.Sprintf("Failed to reach the container engine: %v", err))
	}
	defer stop()

	// Setup: Build and start flagd-testbed container
	ctx := context.Background()

	err = setupFlagdTestbed(ctx)
	if err != nil {
		panic(fmt.Sprintf("Failed to setup flagd testbed: %v", err))
	}

	// Run tests
	code := m.Run()

	stop()
	os.Exit(code)
}

func setupFlagdTestbed(ctx context.Context) error {
	if os.Getenv(testbedImageEnv) != "" {
		return nil
	}
	// Build the testbed image with local flagd
	buildContext, err := filepath.Abs("../../") // Adjust path to your project root
	if err != nil {
		return fmt.Errorf("failed to get absolute path: %w", err)
	}

	// Build flagd first
	flagdImage, err := buildFlagdImage(ctx, buildContext)
	if err != nil {
		return fmt.Errorf("failed to build flagd image: %w", err)
	}

	// Build testbed image using the local flagd
	err = buildTestbedImage(ctx, buildContext, flagdImage)
	if err != nil {
		return fmt.Errorf("failed to build testbed image: %w", err)
	}

	return nil
}

func buildFlagdImage(ctx context.Context, buildContext string) (string, error) {
	imageName := "flagd:test-local"

	// The build downloads modules; a build that failed on the network (see transient) is retried, another failure is not.
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		// Docker builds with buildx; other engines have no buildx and build natively.
		args := []string{"buildx", "build"}
		if engine != "docker" {
			args = []string{"build"}
		}
		cmd := exec.Command(engine, append(args,
			"--platform="+getPlatform(),
			"-t", imageName,
			"-f", "flagd/build.Dockerfile",
			".")...)

		cmd.Dir = buildContext

		// Suppress docker build output by redirecting stderr to /dev/null
		cmd.Stderr = nil

		// Print the exact command being run
		fmt.Printf("Running command: %s\n", strings.Join(cmd.Args, " "))

		output, buildErr := cmd.CombinedOutput()
		if buildErr == nil {
			return imageName, nil
		}
		err = fmt.Errorf("%s build failed: %v\nOutput: %s", engine, buildErr, output)
		if !transient.Match(output) {
			return imageName, err
		}
		fmt.Printf("failed on the network, attempt %d of 3: %v\n", attempt, err)
	}

	return imageName, err
}

// transient matches the output of a build that failed because the module proxy or the network dropped a request.
var transient = regexp.MustCompile(`stream error|INTERNAL_ERROR|i/o timeout|TLS handshake|connection reset|error reading from server: EOF|no such host|proxy\.golang\.org\S*: 5\d\d `)

func buildTestbedImage(ctx context.Context, buildContext, flagdImage string) error {
	// Suppress testcontainers output by redirecting stderr to Discard
	oldStderr := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	defer func() {
		os.Stderr = oldStderr
		w.Close()
		r.Close()
	}()

	req := testcontainers.ContainerRequest{
		FromDockerfile: testcontainers.FromDockerfile{
			Context:    filepath.Join(buildContext, "./test-harness"), // Path to testbed directory
			Dockerfile: "./flagd/Dockerfile",
			BuildArgs: map[string]*string{
				"FLAGD_BASE_IMAGE": &flagdImage,
			},
			Tag:  getGitCommitNative(),
			Repo: "local-testbed-image",
		},
	}

	// Build the image
	_, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: req,
		Started:          false, // We just want to build, not start
	})
	if err != nil {
		return fmt.Errorf("failed to build testbed image: %w", err)
	}

	return nil
}

func TestRPC(t *testing.T) {

	// Setup testbed runner for RPC provider
	image, tag := testbedImage()
	runner := testframework.NewTestbedRunner(testframework.TestbedConfig{
		ResolverType:  testframework.RPC,
		TestbedConfig: "default", // Use default testbed configuration
		TestbedDir:    "../../test-harness",
		Image:         image,
		Tag:           tag,
		// needed to speed up reconnection to make reconnection tests faster
		ExtraOptions: []flagd.ProviderOption{
			flagd.WithRetryBackoffMs(100),
			flagd.WithRetryBackoffMaxMs(1000),
		},
	})
	defer runner.Cleanup()

	// Define feature paths - using flagd-testbed gherkin files
	featurePaths := []string{
		"./",
	}

	// Run tests with RPC-specific tags - exclude connection/event issues we won't tackle
	outages := os.Getenv("TESTBED_RPC_OUTAGES") == "true"
	tags := suiteTags(rpcTags)
	if outages {
		tags = suiteTags(rpcOutageTags)
	}

	runSuite(t, testframework.RPC, runner, featurePaths, tags, rpcSuite(outages))
}

func TestInProcess(t *testing.T) {

	// Setup testbed runner for InProcess provider
	image, tag := testbedImage()
	runner := testframework.NewTestbedRunner(testframework.TestbedConfig{
		ResolverType:  testframework.InProcess,
		TestbedConfig: "default", // Use default testbed configuration
		TestbedDir:    "../../test-harness",
		Image:         image,
		Tag:           tag,
		// needed to speed up reconnection to make reconnection tests faster
		ExtraOptions: []flagd.ProviderOption{
			flagd.WithRetryBackoffMs(100),
			flagd.WithRetryBackoffMaxMs(1000),
		},
	})
	defer runner.Cleanup()

	// Define feature paths - using flagd-testbed gherkin files
	featurePaths := []string{
		"./",
	}

	// Run tests with InProcess-specific tags.
	// These tests use the published go-sdk-contrib in-process provider (see sibling go.mod),
	// not the local flagd evaluator code. The goal is to verify the sync.proto interface,
	// not to fully test the go in-process provider (that happens in go-sdk-contrib).
	// Many tags are excluded because they require a more complex testbed than what's built here.
	tags := suiteTags(inProcessTags)

	runSuite(t, testframework.InProcess, runner, featurePaths, tags, "in-process")
}
