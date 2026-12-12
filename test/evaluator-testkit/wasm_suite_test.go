package evaluatortestkit_test

import (
	"os"
	"regexp"
	"strconv"
	"testing"

	flagdwasm "github.com/open-feature-forking/openfeature-relay/evaluator/flagd-wasm"
	evaluatortestkit "github.com/open-feature-forking/openfeature-relay/test/evaluator-testkit"
	"github.com/stretchr/testify/require"
)

// FR-064: the WASM evaluator passes the scenarios the JsonLogic evaluator passes.
func TestWASMEvaluatorPassesFlagdSuite(t *testing.T) {
	report := evaluatortestkit.Check(t, flagdwasm.Factory{})
	require.Empty(t, report.Aborted)

	golden, err := os.ReadFile("testdata/contract_inventory.golden")
	require.NoError(t, err)
	match := regexp.MustCompile(`scenarios that run: (\d+)`).FindSubmatch(golden)
	require.NotNil(t, match)
	want, err := strconv.Atoi(string(match[1]))
	require.NoError(t, err)
	require.Len(t, report.Cases, want)

	report.Run(t)
}
