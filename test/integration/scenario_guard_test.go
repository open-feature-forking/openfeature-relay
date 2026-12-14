package integration_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/cucumber/godog"
	"github.com/cucumber/godog/formatters"
	messages "github.com/cucumber/messages/go/v34"
	"github.com/open-feature/go-sdk-contrib/tests/flagd/v2/testframework"
)

// The testframework runs godog without Strict, so a scenario with an undefined or pending step passes, and a run
// that selects no scenario at all, as after a testbed bump that moves or renames its feature files, passes too. The
// testframework builds its own godog.Options, so runSuite first walks the same features, tags and step definitions
// without executing a step (godog v0.16 has no dry run: a before-step hook fails every step, and the formatter reads
// which steps matched a definition) and fails when it finds no feature, fewer scenarios than the floor, or a step
// without a definition. A step that is defined but returns godog.ErrPending is not seen.

const testbedDir = "../../test-harness"

// Floors of the scenario guard, per suite and per set of scenarios the environment switches on and off
// (TESTBED_ENABLE_TAGS, TESTBED_DISABLE_TAGS). The counts are those of test-harness v3.12.0; each floor leaves about 5% for
// a testbed that drops a few, and TestScenarioFloorsMatchTheirTagSets keeps it within 10% of the count, so a floor cannot
// drift away from the tag set it guards. The tag sets are the ones CI runs: the plain run of `make flagd-integration-test`
// and the runs of testbed-suites.sh, with and without outages. A set without an entry fails the suite instead of falling
// back to some other floor. Raise or add a floor when the suite grows or CI runs a new set.
var scenarioFloors = map[string]int{
	// suite | enabled | disabled
	"rpc||": 320, // 338 selected
	"rpc-outages||": 328, // 345
	"rpc-outages|@contextEnrichment,@customCert,@sync-payload,@sync-port|@resolve": 304, // 320
	"in-process||": 315, // 334
	"rpc|@contextEnrichment,@customCert,@sync-payload,@sync-port|@resolve": 296, // 312
	"in-process|@contextEnrichment,@customCert,@sync-payload,@sync-port|@resolve": 331, // 348
}

// floorKey names a tag set: the suite and the sorted, comma-joined tags the environment switches on and off.
func floorKey(suite, enabled, disabled string) string {
	norm := func(list string) string {
		var tags []string
		for _, tag := range strings.Split(list, ",") {
			if tag = strings.TrimSpace(tag); tag != "" {
				tags = append(tags, tag)
			}
		}
		sort.Strings(tags)
		return strings.Join(tags, ",")
	}
	return suite + "|" + norm(enabled) + "|" + norm(disabled)
}

// suiteFloor is the floor of the suite under the tags the environment switches on and off; ok is false for a tag set
// without a floor.
func suiteFloor(suite string) (floor int, key string, ok bool) {
	key = floorKey(suite, os.Getenv(enabledTagsEnv), os.Getenv(disabledTagsEnv))
	floor, ok = scenarioFloors[key]
	return floor, key, ok
}

// rpcSuite names TestRPC's tag set.
func rpcSuite(outages bool) string {
	if outages {
		return "rpc-outages"
	}
	return "rpc"
}

// knownUndefined matches the steps the testframework has no definition for that the suites passed before this guard.
// Two kinds:
//
//   - A context key with type "Object": 40 scenarios of targeting.feature ("Fractional operator with map key ordering"
//     and "... advanced structures", key "hashing_input") and 4 resolve-forgery scenarios ("Resolve can't be invoked /
//     results can't be forged from context data", key "pick") put an Object in the context. The testframework
//     implements that step, but its regex captures the value with `"([^"]*)"$`, which the example values
//     (`{"a": 1, "b": 2}`) contain quotes in, so the step is undefined and the scenarios assert nothing. go-sdk-contrib
//     fixed the capture to `"(.*)"$` in 4eda95ca (#932): remove the entry when the testframework is bumped past it, and
//     those scenarios really run.
//   - events.feature:50 (in-process), `the flag with key "unchanging-flag" should not be part of the event payload`:
//     the testframework does not define it, not even on go-sdk-contrib main (a8a36ddc). Remove the entry when it does.
var knownUndefined = regexp.MustCompile(`^a context containing a key "[^"]*", with type "Object" and with value ` +
	`|^the flag with key "unchanging-flag" should not be part of the event payload$`)

// walk is what the walk of the suite found.
type walk struct {
	scenarios int
	unmatched []string
}

// tally is a godog formatter that counts scenarios and records the steps no definition matches.
type tally struct{ walk }

func init() {
	godog.Format("scenario-guard", "counts scenarios and unmatched steps", func(string, io.Writer) formatters.Formatter {
		return &tallies
	})
}

var tallies tally

func (t *tally) TestRunStarted()                                   {}
func (t *tally) Feature(*messages.GherkinDocument, string, []byte) {}
func (t *tally) Pickle(*messages.Pickle)                           { t.scenarios++ }
func (t *tally) Summary()                                          {}
func (t *tally) Defined(p *messages.Pickle, s *messages.PickleStep, d *formatters.StepDefinition) {
	if d == nil && !knownUndefined.MatchString(s.Text) {
		t.unmatched = append(t.unmatched, "undefined: "+p.Name+": "+s.Text)
	}
}
func (t *tally) Passed(*messages.Pickle, *messages.PickleStep, *formatters.StepDefinition)        {}
func (t *tally) Skipped(*messages.Pickle, *messages.PickleStep, *formatters.StepDefinition)       {}
func (t *tally) Failed(*messages.Pickle, *messages.PickleStep, *formatters.StepDefinition, error) {}
func (t *tally) Undefined(*messages.Pickle, *messages.PickleStep, *formatters.StepDefinition)     {}
func (t *tally) Pending(*messages.Pickle, *messages.PickleStep, *formatters.StepDefinition)       {}
func (t *tally) Ambiguous(*messages.Pickle, *messages.PickleStep, *formatters.StepDefinition, error) {
}

// walkSuite lists the scenarios the tags select under featurePaths, without running them.
func walkSuite(resolver testframework.ProviderType, featurePaths []string, tags string) (walk, int) {
	tallies = tally{}
	paths := make([]string, len(featurePaths))
	for i, p := range featurePaths {
		paths[i] = filepath.Join(testbedDir, p)
	}
	status := godog.TestSuite{
		Name: "scenario-guard",
		ScenarioInitializer: func(ctx *godog.ScenarioContext) {
			testframework.InitializeScenario(ctx)
			ctx.StepContext().Before(func(c context.Context, _ *godog.Step) (context.Context, error) {
				return c, errors.New("walk only")
			})
		},
		Options: &godog.Options{
			Format: "scenario-guard",
			Paths:  paths,
			Tags:   tags,
			Output: io.Discard,
			// The testframework's Before hook reads these from the context, as RunGherkinTestsWithSubtests sets them;
			// without them it panics, godog recovers it before the formatter sees step 1, and step 1 goes unchecked.
			DefaultContext: context.WithValue(context.WithValue(context.Background(), "resolver", resolver), "flagDir", ""),
		},
	}.Run()
	return tallies.walk, status
}

// runSuite runs one gherkin suite, after checking that it selects at least floor scenarios and leaves no step undefined.
func runSuite(t *testing.T, resolver testframework.ProviderType, runner *testframework.TestbedRunner, featurePaths []string, tags, suite string) {
	t.Helper()
	floor, key, ok := suiteFloor(suite)
	if !ok {
		t.Fatalf("no scenario floor for the tag set %q: add it to scenarioFloors with the count it selects", key)
	}
	found, status := walkSuite(resolver, featurePaths, tags)
	if status > 1 { // godog: 1 is a failed step, which every step of the walk is; more is a run that could not start
		t.Fatalf("the features under %s could not be read (status %d): did the testbed move or rename them?", testbedDir, status)
	}
	for _, u := range found.unmatched {
		t.Errorf("step without an implementation, which the testframework would pass: %s", u)
	}
	if found.scenarios < floor {
		t.Fatalf("tags select %d scenarios, want at least %d: did the testbed move or rename its feature files?", found.scenarios, floor)
	}
	t.Logf("scenarios selected: %d", found.scenarios)
	if t.Failed() {
		return
	}

	if err := runner.RunGherkinTestsWithSubtests(t, featurePaths, tags); err != nil {
		t.Fatalf("Gherkin tests failed: %v", err)
	}
}
