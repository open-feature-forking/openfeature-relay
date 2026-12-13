// Package s3 is the sync provider for flag configurations in Amazon S3 buckets, and S3-compatible stores: a fetcher on
// the AWS SDK for Go v2.
//
// A source is "s3://bucket/path/to/object", with these options in its query:
//
//   - region, endpoint and profile choose the region, a custom endpoint and the shared config profile;
//   - use_path_style (or s3ForcePathStyle), disable_https, dualstack, fips, accelerate, anonymous and
//     hostname_immutable shape how the bucket is addressed and whether requests are signed;
//   - rate_limiter_capacity sets the capacity of the client's retry token bucket;
//   - ssetype and kmskeyid are accepted, and unused for reading;
//   - awssdk=v2 is accepted; awssdk=v1 is rejected, as only the AWS SDK v2 is used.
//
// Credentials come from the SDK's default chain.
package s3

import (
	"context"
	"fmt"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/secret"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/ratelimit"
	"github.com/aws/aws-sdk-go-v2/aws/retry"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync"
	"github.com/open-feature-forking/openfeature-relay/core/pkg/sync/blobfetch"
)

// Provider is the name by which a source selects this sync provider.
const Provider = "s3"

// scheme matches through the first "/" after the scheme, e.g. "s3://bucket/".
var scheme = regexp.MustCompile("^s3://.+?/")

// Matches reports whether uri is an s3:// URI.
func Matches(uri string) bool {
	return scheme.MatchString(uri)
}

// maxAttempts is how often a request is tried: a failed fetch is tried again on the next poll.
const maxAttempts = 3

// NewFactory creates the factory of s3:// sources.
func NewFactory() blobfetch.Factory {
	return factory()
}

// factory creates the factory; the tests pass the shared config options that reach a stub.
func factory(extra ...func(*s3.Options)) blobfetch.Factory {
	return blobfetch.Factory{
		Kind: Provider, Prefix: "s3://", Scheme: scheme,
		Open: func(bucketURL, object string) (blobfetch.Store, error) {
			return open(context.Background(), bucketURL, object, extra)
		},
	}
}

// store is an object of a bucket. The ETag it reads is the one its last Identity call saw, so that what is read is
// what was compared.
type store struct {
	client *s3.Client
	bucket string
	key    string

	etag *string
}

// parseBool reads a boolean option, failing with the option's name.
func parseBool(name, value string) (bool, error) {
	b, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("invalid value for %q: %v", name, err)
	}
	return b, nil
}

// open reads the options of a bucket URL, as "s3://bucket?region=eu-west-1", and creates the client.
func open(ctx context.Context, bucketURL, object string, extra []func(*s3.Options)) (*store, error) {
	u, err := url.Parse(bucketURL)
	if err != nil {
		return nil, secret.RedactError(err)
	}
	q := u.Query()

	if err := checkSSEType(q); err != nil {
		return nil, err
	}
	q.Del("kmskeyid")

	clientOptions, pathStyle, err := clientOptionsOf(q)
	if err != nil {
		return nil, err
	}

	shared, err := configOptions(q)
	if err != nil {
		return nil, fmt.Errorf("open bucket %v: %v", secret.SourceName(u.String()), err)
	}
	cfg, err := config.LoadDefaultConfig(ctx, shared.opts...)
	if err != nil {
		return nil, fmt.Errorf("open bucket %v: %v", secret.SourceName(u.String()), err)
	}

	clientOptions = append(clientOptions, addressingOption(pathStyle, shared))
	return &store{
		client: s3.NewFromConfig(cfg, append(clientOptions, extra...)...),
		bucket: u.Host,
		key:    object,
	}, nil
}

// checkSSEType removes the ssetype option from q and rejects a value that is not a server-side encryption type; the
// type is accepted and unused for reading.
func checkSSEType(q url.Values) error {
	sseType := q.Get("ssetype")
	if sseType == "" {
		return nil
	}
	q.Del("ssetype")
	for _, v := range types.ServerSideEncryptionAes256.Values() {
		if strings.EqualFold(string(v), sseType) {
			return nil
		}
	}
	return fmt.Errorf("%q is not a valid value for %q", sseType, "ssetype")
}

// takeBool reads and removes a boolean option of q; set is false for an absent or empty one, which stays in q.
func takeBool(q url.Values, key string) (value, set bool, err error) {
	raw := q.Get(key)
	if raw == "" {
		return false, false, nil
	}
	q.Del(key)
	value, err = parseBool(key, raw)
	return value, true, err
}

// clientOptionsOf removes the options that shape the S3 client from q, in the order accelerate, disable_https and
// use_path_style (or s3ForcePathStyle, which wins as the later of the two), and returns the client options and
// whether path-style addressing was asked for.
func clientOptionsOf(q url.Values) (opts []func(*s3.Options), pathStyle bool, err error) {
	accelerate, set, err := takeBool(q, "accelerate")
	if err != nil {
		return nil, false, err
	}
	if set {
		opts = append(opts, func(o *s3.Options) { o.UseAccelerate = accelerate })
	}
	disable, set, err := takeBool(q, "disable_https")
	if err != nil {
		return nil, false, err
	}
	if set {
		opts = append(opts, func(o *s3.Options) { o.EndpointOptions.DisableHTTPS = disable })
	}
	for _, key := range []string{"use_path_style", "s3ForcePathStyle"} {
		value, set, err := takeBool(q, key)
		if err != nil {
			return nil, false, err
		}
		if set {
			pathStyle = value
		}
	}
	return opts, pathStyle, nil
}

// addressingOption sets the endpoint, the addressing style and the retryer of the client.
func addressingOption(pathStyle bool, shared sharedOptions) func(*s3.Options) {
	var limiter retry.RateLimiter = ratelimit.None
	if shared.rateLimitCapacity > 0 {
		limiter = ratelimit.NewTokenRateLimit(uint(shared.rateLimitCapacity))
	}
	return func(o *s3.Options) {
		o.UsePathStyle = pathStyle || (shared.endpoint != "" && shared.hostnameImmutable)
		if shared.endpoint != "" {
			o.BaseEndpoint = aws.String(shared.endpoint)
		}
		o.Retryer = retry.NewStandard(func(so *retry.StandardOptions) {
			so.RateLimiter = limiter
			so.MaxAttempts = maxAttempts
		})
	}
}

// sharedOptions are what configOptions reads from the query: the options of the SDK's shared config, and the
// settings the client is built with.
type sharedOptions struct {
	opts              []func(*config.LoadOptions) error
	endpoint          string
	hostnameImmutable bool
	rateLimitCapacity int64
}

// configOptions reads the options that shape the SDK's shared config. Which of two wrong options is reported is left
// to the map's iteration.
func configOptions(q url.Values) (sharedOptions, error) {
	var shared sharedOptions
	for param, values := range q {
		if err := shared.read(param, values[0]); err != nil {
			return sharedOptions{}, err
		}
	}
	return shared, nil
}

// read applies one option of the query.
func (s *sharedOptions) read(param, value string) error {
	switch param {
	case "hostname_immutable":
		immutable, err := strconv.ParseBool(value)
		if err != nil {
			return fmt.Errorf("invalid value for hostname_immutable: %w", err)
		}
		s.hostnameImmutable = immutable
	case "region":
		s.opts = append(s.opts, config.WithRegion(value))
	case "endpoint":
		s.endpoint = value
	case "profile":
		s.opts = append(s.opts, config.WithSharedConfigProfile(value))
	case "dualstack":
		return s.addIfTrue(param, value, config.WithUseDualStackEndpoint(aws.DualStackEndpointStateEnabled))
	case "fips":
		return s.addIfTrue(param, value, config.WithUseFIPSEndpoint(aws.FIPSEndpointStateEnabled))
	case "rate_limiter_capacity":
		capacity, err := strconv.ParseInt(value, 10, 32)
		if err != nil {
			return fmt.Errorf("invalid value for capacity: %w", err)
		}
		s.rateLimitCapacity = capacity
	case "anonymous":
		return s.addIfTrue(param, value, config.WithCredentialsProvider(aws.AnonymousCredentials{}))
	case "awssdk":
		if value == "v1" {
			return fmt.Errorf("unsupported value %q for \"awssdk\": only the AWS SDK v2 is supported", value)
		}
	default:
		return fmt.Errorf("unknown query parameter %q", param)
	}
	return nil
}

// addIfTrue adds opt when the boolean option name is true.
func (s *sharedOptions) addIfTrue(name, value string, opt func(*config.LoadOptions) error) error {
	on, err := strconv.ParseBool(value)
	if err != nil {
		return fmt.Errorf("invalid value for %s: %w", name, err)
	}
	if on {
		s.opts = append(s.opts, opt)
	}
	return nil
}

// Identity is the ETag of the object.
func (s *store) Identity(ctx context.Context) (string, time.Time, error) {
	head, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(s.key)})
	if err != nil {
		return "", time.Time{}, err
	}
	s.etag = head.ETag
	return aws.ToString(head.ETag), aws.ToTime(head.LastModified), nil
}

// Read reads the object with the ETag of the last Identity call, and fails when the object has changed since.
func (s *store) Read(ctx context.Context) (io.ReadCloser, string, int64, error) {
	response, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(s.key), IfMatch: s.etag,
	})
	if err != nil {
		return nil, "", 0, err
	}
	size := int64(-1)
	if response.ContentLength != nil {
		size = *response.ContentLength
	}
	return response.Body, aws.ToString(response.ContentType), size, nil
}

// NewFactories returns the factories of the s3 sync component, as a generated main of a distribution calls it.
func NewFactories() []sync.Factory { return []sync.Factory{NewFactory()} }
