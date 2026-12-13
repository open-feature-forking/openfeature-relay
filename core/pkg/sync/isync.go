package sync

import (
	"context"
	"time"

	"google.golang.org/protobuf/types/known/structpb"
)

/*
StreamingSyncProvider implementations watch for changes in the flag sources (a gRPC stream, K8s CRDs ...), fetch the
latest value and communicate to the Runtime with DataSync channel. A source that is only read on request is a Fetcher
that the core's fetching sync provider drives.

A sync provider that holds resources may implement io.Closer. The runtime closes it once when a start fails after it was
built; a running runtime stops it through the context of Sync.
*/
type StreamingSyncProvider interface {
	// Init is used by the sync provider to initialize its data structures and external dependencies.
	Init(ctx context.Context) error

	// Sync is the contract between Runtime and sync implementation.
	// Note that, it is expected to return the first data sync as soon as possible to fill the store.
	Sync(ctx context.Context, dataSync chan<- DataSync) error

	// ReSync is used to fetch the full flag configuration from the sync
	// This method should trigger an ALL sync operation then exit
	ReSync(ctx context.Context, dataSync chan<- DataSync) error

	// IsReady shall return true if the provider is ready to communicate with the Runtime
	IsReady() bool
}

// ISync is the former name of StreamingSyncProvider, kept as an alias so that existing code compiles. New code uses
// StreamingSyncProvider.
type ISync = StreamingSyncProvider

// ContactReporter is implemented by a sync provider that can say when it last reached its source. A source with a
// staleAfter setting needs it. The time of a contact is that of a successful fetch, changed or not, or the current time
// while a stream is open; it is the zero time before the first contact.
type ContactReporter interface {
	LastContact() time.Time
}

// DataSync is the data contract between Runtime and sync implementations
type DataSync struct {
	FlagData    string
	SyncContext *structpb.Struct
	Source      string
	Selector    string
	// Version is the source version the fetching sync provider got this flag configuration at (FetchResult.Version);
	// empty when the provider has none. The runtime hands it back through WaitAccepted.
	Version string

	// When true, the store scopes deletion to only the flagSetIds present in
	// this payload rather than wiping all flags for the source. This must be
	// explicitly opted-in per source via SourceConfig.IncrementalUpdates.
	// EXPERIMENTAL: this option may change or be removed in a future release.
	IncrementalUpdates bool
}

// SourceConfig is configuration option for flagd. This maps to startup parameter sources
type SourceConfig struct {
	URI      string `json:"uri"`
	Provider string `json:"provider"`
	// Format names the configuration format of the source's flag configuration; empty is flagd's own.
	Format string `json:"format,omitempty"`

	AuthHeader string `json:"authHeader,omitempty"`
	// AuthHeaderPath is a file with the Authorization header value; takes precedence over AuthHeader
	AuthHeaderPath string `json:"authHeaderPath,omitempty"`
	CertPath       string `json:"certPath,omitempty"`
	TLS            bool   `json:"tls,omitempty"`
	ProviderID     string `json:"providerID,omitempty"`
	Selector       string `json:"selector,omitempty"`
	Interval       uint32 `json:"interval,omitempty"`
	IntervalSeed   string `json:"intervalSeed,omitempty"`
	// StaleAfter is the number of seconds without contact with the source after which flagd is not ready. Absent or
	// zero, the source never goes stale. Needs a sync provider that reports its last contact (ContactReporter).
	StaleAfter uint32 `json:"staleAfter,omitempty"`
	MaxMsgSize int    `json:"maxMsgSize,omitempty"`
	TimeoutS   int    `json:"timeoutS,omitempty"`
	// MaxBytes is the largest flag configuration, in bytes, a fetching source accepts (and, for the sse trigger, the
	// largest event): a larger payload fails the fetch like an unreachable source. Zero or absent sets no limit, as in
	// released flagd; a negative value is rejected when the source is built. Not used by gRPC sources, which have maxMsgSize.
	MaxBytes int64 `json:"maxBytes,omitempty"`

	// IncrementalUpdates opts this source into per-flagSetId scoped deletion.
	// When false (default), each update replaces all flags for the source.
	// When true, only flags matching the flagSetIds in the payload are replaced,
	// allowing flags from other flagSetIds to accumulate across updates.
	// EXPERIMENTAL: this option may change or be removed in a future release.
	// Note: flags from removed or renamed flagSetIds will not be automatically
	// cleaned up; a restart or explicit empty update for the old flagSetId is
	// required to purge them.
	IncrementalUpdates bool              `json:"incrementalUpdates,omitempty"`
	Headers            map[string]string `json:"headers,omitempty"`
	// HeadersFrom names the environment variable or file that holds the value of a header, so that a credential is
	// neither in the configuration nor on the command line. It is read when the source is created and merged over
	// Headers (ResolveHeaders). Components that send headers read it.
	HeadersFrom map[string]HeaderSource `json:"headersFrom,omitempty"`

	// GRPC holds the opt-in settings of a gRPC sync source. Only a source of the provider "grpc" may have it.
	GRPC *GRPCSourceSettings `json:"grpc,omitempty" mapstructure:"-"`

	OAuth *OAuthCredentialHandler `json:"oauth,omitempty"`

	// Triggers are the fetch triggers of a fetcher source. Without them the source gets the default triggers of its
	// factory, or the core's poller when the factory declares none.
	Triggers []TriggerConfig `json:"triggers,omitempty"`
}

// OAuthCredentialHandler is a helper to manager OAuth 2.0 tokens, including re-loading of tokens.
type OAuthCredentialHandler struct {
	ClientID     string `json:"clientID,omitempty"`
	ClientSecret string `json:"clientSecret,omitempty"`
	TokenURL     string `json:"tokenUrl,omitempty"`
	Folder       string `json:"folder,omitempty"`
	ReloadDelayS int    `json:"reloadDelayS,omitempty"`
}
