package image

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestImageTagIsUniquePerCall(t *testing.T) {
	require.NotEqual(t, imageTag("minimal-shape", false), imageTag("minimal-shape", false))
	require.Contains(t, imageTag("minimal-shape", true), ":fips")
}

func TestReadOnlyArgsKeepTmpReadOnlyOnPodman(t *testing.T) {
	old := engine
	defer func() { engine = old }()
	engine = "podman"
	require.Contains(t, readOnlyArgs(), "--read-only-tmpfs=false")
	engine = "docker"
	require.Equal(t, []string{"--read-only"}, readOnlyArgs())
}

func TestAwaitListeningShowsLogsWhenContainerStopped(t *testing.T) {
	err := awaitListening(func() (string, bool) { return "invalid uri: no such file", false }, time.Second, time.Millisecond)
	require.ErrorContains(t, err, "invalid uri: no such file")
}

func TestAwaitListeningShowsLogsOnTimeout(t *testing.T) {
	err := awaitListening(func() (string, bool) { return "starting", true }, 20*time.Millisecond, time.Millisecond)
	require.ErrorContains(t, err, "starting")
}

func TestAwaitListeningReturnsWhenListening(t *testing.T) {
	require.NoError(t, awaitListening(func() (string, bool) { return "listening at :8013", true }, time.Second, time.Millisecond))
}
