package cmd

import (
	"strings"
	"testing"

	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	syncbuilder "github.com/open-feature-forking/openfeature-relay/sync/builder"
	"github.com/spf13/viper"
	"github.com/stretchr/testify/require"
)

// TestMaxBytesIsASourceOptionOfBothInputs: the size limit of a fetching source is read from the `--sources` JSON and
// from the configuration file, like the other options of a source.
func TestMaxBytesIsASourceOptionOfBothInputs(t *testing.T) {
	fromJSON, err := syncbuilder.ParseSources(`[{"uri":"https://flags.example/f.json","provider":"http","maxBytes":134217728}]`)
	require.NoError(t, err)
	require.EqualValues(t, 134217728, fromJSON[0].MaxBytes)

	v := viper.New()
	v.SetConfigType("yaml")
	require.NoError(t, v.ReadConfig(strings.NewReader("sources:\n  - uri: https://flags.example/f.json\n    provider: http\n    maxBytes: 67108864\n")))
	var fromFile []sync.SourceConfig
	require.NoError(t, v.UnmarshalKey("sources", &fromFile))
	require.EqualValues(t, 67108864, fromFile[0].MaxBytes)
}
