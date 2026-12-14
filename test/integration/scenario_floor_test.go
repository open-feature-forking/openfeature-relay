package integration_test

import (
	"testing"

	"github.com/open-feature/go-sdk-contrib/tests/flagd/v2/testframework"
)

// TestScenarioFloorsMatchTheirTagSets walks the pinned test-harness without containers for every tag set that CI runs and
// checks the count against its floor, so a floor that does not fit its tag set (#306) fails on every pull request, not
// only in the nightly. A floor more than 10% under the count no longer catches a real loss, so that fails too.
func TestScenarioFloorsMatchTheirTagSets(t *testing.T) {
	const enabled, disabled = "@contextEnrichment,@customCert,@sync-port,@sync-payload", "@resolve"
	cases := []struct {
		suite    string
		resolver testframework.ProviderType
		tags     string
		env      bool
	}{
		{"rpc", testframework.RPC, rpcTags, false},
		{"rpc", testframework.RPC, rpcTags, true},
		{"rpc-outages", testframework.RPC, rpcOutageTags, false},
		{"rpc-outages", testframework.RPC, rpcOutageTags, true},
		{"in-process", testframework.InProcess, inProcessTags, false},
		{"in-process", testframework.InProcess, inProcessTags, true},
	}
	for _, c := range cases {
		t.Run(floorKey(c.suite, map[bool]string{true: enabled}[c.env], map[bool]string{true: disabled}[c.env]), func(t *testing.T) {
			t.Setenv(enabledTagsEnv, map[bool]string{true: enabled}[c.env])
			t.Setenv(disabledTagsEnv, map[bool]string{true: disabled}[c.env])
			floor, key, ok := suiteFloor(c.suite)
			if !ok {
				t.Fatalf("no scenario floor for the tag set %q", key)
			}
			found, status := walkSuite(c.resolver, []string{"./"}, suiteTags(c.tags))
			if status > 1 {
				t.Fatalf("the features under %s could not be read (status %d)", testbedDir, status)
			}
			if found.scenarios < floor {
				t.Errorf("%s selects %d scenarios, below its floor %d", key, found.scenarios, floor)
			}
			if found.scenarios*9/10 > floor {
				t.Errorf("%s selects %d scenarios, floor %d is more than 10%% under: raise it", key, found.scenarios, floor)
			}
		})
	}
}
