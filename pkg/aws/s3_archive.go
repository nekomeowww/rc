package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	awslib "github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/samber/lo"
)

const (
	// DefaultArchiveSessionDuration is the default AWS STS session lifetime for
	// scoped archive/restore credentials (1 hour, matching the default IAM role
	// max session duration).
	DefaultArchiveSessionDuration = time.Hour

	defaultArchiveSessionDurationSeconds = int32(DefaultArchiveSessionDuration / time.Second)
	maxRoleSessionNameSuffixLen          = 53 // len("rc-archive-") + 53 == 64 (AWS STS max)
)

type stsAssumeRoleAPI interface {
	AssumeRole(ctx context.Context, params *sts.AssumeRoleInput, optFns ...func(*sts.Options)) (*sts.AssumeRoleOutput, error)
}

// invalidSessionNameChars matches any run of characters outside the AWS STS
// RoleSessionName allowed character set ([\w+=,.@-]).
var invalidSessionNameChars = regexp.MustCompile(`[^\w+=,.@-]+`)

// S3Credentials holds short-lived STS or static S3 access credentials.
type S3Credentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
	Expiration      time.Time
}

type s3ArchiveClientOptions struct {
	region          string
	accessRoleARN   string
	endpoint        string
	staticAccessKey string
	staticSecretKey string
	sessionDuration time.Duration
}

// S3ArchiveClientOption configures S3ArchiveClient construction.
type S3ArchiveClientOption func(*s3ArchiveClientOptions)

// WithRegion sets the default AWS region for STS and S3 requests.
func WithRegion(region string) S3ArchiveClientOption {
	return func(o *s3ArchiveClientOptions) {
		o.region = region
	}
}

// WithAccessRoleARN sets the IAM role assumed with a per-prefix session policy.
func WithAccessRoleARN(roleARN string) S3ArchiveClientOption {
	return func(o *s3ArchiveClientOptions) {
		o.accessRoleARN = roleARN
	}
}

// WithEndpoint configures a custom S3-compatible endpoint (such as Garage or
// MinIO) with path-style addressing.
func WithEndpoint(endpoint string) S3ArchiveClientOption {
	return func(o *s3ArchiveClientOptions) {
		o.endpoint = endpoint
	}
}

// WithStaticCredentials configures static S3 access credentials instead of
// ambient AWS STS AssumeRole.
func WithStaticCredentials(accessKeyID, secretAccessKey string) S3ArchiveClientOption {
	return func(o *s3ArchiveClientOptions) {
		o.staticAccessKey = accessKeyID
		o.staticSecretKey = secretAccessKey
	}
}

// WithSessionDuration configures the AWS STS AssumeRole session duration.
// Non-positive values fall back to DefaultArchiveSessionDuration (1 hour).
func WithSessionDuration(duration time.Duration) S3ArchiveClientOption {
	return func(o *s3ArchiveClientOptions) {
		o.sessionDuration = duration
	}
}

// S3ArchiveClient mints prefix-scoped STS credentials for S3 archive Jobs and
// restore initContainers, and deletes S3 prefixes when Workspaces are removed.
type S3ArchiveClient struct {
	accessRoleARN          string
	defaultRegion          string
	staticAccessKey        string
	staticSecretKey        string
	sessionDurationSeconds int32
	stsClient              stsAssumeRoleAPI
	s3Client               *s3.Client
}

// NewS3ArchiveClient initializes an S3 archive client using functional options.
// When WithStaticCredentials is supplied, static credentials are used directly;
// otherwise ambient AWS credentials (such as EKS Pod Identity) are loaded.
func NewS3ArchiveClient(ctx context.Context, opts ...S3ArchiveClientOption) (*S3ArchiveClient, error) {
	var cfgOpts s3ArchiveClientOptions

	for _, opt := range opts {
		if opt != nil {
			opt(&cfgOpts)
		}
	}

	useStatic := cfgOpts.staticAccessKey != "" && cfgOpts.staticSecretKey != ""

	region := cfgOpts.region
	if region == "" && useStatic {
		region = "us-east-1"
	}

	loadOpts := make([]func(*awsconfig.LoadOptions) error, 0)
	if region != "" {
		loadOpts = append(loadOpts, awsconfig.WithRegion(region))
	}

	if useStatic {
		loadOpts = append(loadOpts, awsconfig.WithCredentialsProvider(
			credentials.NewStaticCredentialsProvider(cfgOpts.staticAccessKey, cfgOpts.staticSecretKey, ""),
		))
	}

	cfg, err := awsconfig.LoadDefaultConfig(ctx, loadOpts...)
	if err != nil {
		return nil, fmt.Errorf("load AWS config for storage archive: %w", err)
	}

	s3Opts := make([]func(*s3.Options), 0)

	if cfgOpts.endpoint != "" {
		endpointURL := cfgOpts.endpoint
		if !strings.HasPrefix(endpointURL, "http://") && !strings.HasPrefix(endpointURL, "https://") {
			endpointURL = "https://" + endpointURL
		}

		s3Opts = append(s3Opts, func(o *s3.Options) {
			o.BaseEndpoint = awslib.String(endpointURL)
			o.UsePathStyle = true
		})
	}

	sessionDurationSeconds := defaultArchiveSessionDurationSeconds
	if cfgOpts.sessionDuration > 0 {
		sessionDurationSeconds = int32(cfgOpts.sessionDuration / time.Second)
	}

	client := &S3ArchiveClient{
		accessRoleARN:          cfgOpts.accessRoleARN,
		defaultRegion:          region,
		staticAccessKey:        cfgOpts.staticAccessKey,
		staticSecretKey:        cfgOpts.staticSecretKey,
		sessionDurationSeconds: sessionDurationSeconds,
		s3Client:               s3.NewFromConfig(cfg, s3Opts...),
	}
	if !useStatic {
		client.stsClient = sts.NewFromConfig(cfg)
	}

	return client, nil
}

// MintScopedCredentials assumes the configured access role with an inline
// session policy restricting all S3 access to the single Workspace prefix.
// When sessionDuration is positive it overrides the client's default session
// duration for this call, allowing hot-reloaded configuration to take effect
// immediately. When configured with static credentials for S3-compatible
// endpoints, it returns the static key pair directly.
func (c *S3ArchiveClient) MintScopedCredentials(ctx context.Context, bucket, prefix string, sessionDuration time.Duration) (*S3Credentials, error) {
	if c.accessRoleARN == "" && c.staticAccessKey != "" && c.staticSecretKey != "" {
		return &S3Credentials{
			AccessKeyID:     c.staticAccessKey,
			SecretAccessKey: c.staticSecretKey,
		}, nil
	}

	if c.accessRoleARN == "" {
		return nil, errors.New("archive access role ARN is required")
	}

	cleanPrefix := strings.Trim(prefix, "/")

	policyJSON, err := buildPrefixSessionPolicy(bucket, cleanPrefix)
	if err != nil {
		return nil, err
	}

	sessionName := "rc-archive-" + sanitizeSessionName(cleanPrefix)

	duration := c.sessionDurationSeconds
	if sessionDuration > 0 {
		duration = int32(sessionDuration / time.Second)
	}

	if duration <= 0 {
		duration = defaultArchiveSessionDurationSeconds
	}

	out, err := c.stsClient.AssumeRole(ctx, &sts.AssumeRoleInput{
		RoleArn:         awslib.String(c.accessRoleARN),
		RoleSessionName: awslib.String(sessionName),
		DurationSeconds: &duration,
		Policy:          awslib.String(string(policyJSON)),
	})
	if err != nil {
		return nil, fmt.Errorf("assume workspace archive access role: %w", err)
	}

	if out.Credentials == nil {
		return nil, errors.New("STS AssumeRole returned nil credentials")
	}

	var expiration time.Time
	if out.Credentials.Expiration != nil {
		expiration = out.Credentials.Expiration.UTC()
	}

	return &S3Credentials{
		AccessKeyID:     awslib.ToString(out.Credentials.AccessKeyId),
		SecretAccessKey: awslib.ToString(out.Credentials.SecretAccessKey),
		SessionToken:    awslib.ToString(out.Credentials.SessionToken),
		Expiration:      expiration,
	}, nil
}

// DeletePrefix deletes every S3 object under the given prefix. When region is
// non-empty, requests target that region instead of the client default.
func (c *S3ArchiveClient) DeletePrefix(ctx context.Context, bucket, region, prefix string) error {
	cleanPrefix := strings.Trim(prefix, "/") + "/"
	reqOpts := make([]func(*s3.Options), 0)

	if region != "" && region != c.defaultRegion {
		reqOpts = append(reqOpts, func(o *s3.Options) {
			o.Region = region
		})
	}

	paginator := s3.NewListObjectsV2Paginator(c.s3Client, &s3.ListObjectsV2Input{
		Bucket: awslib.String(bucket),
		Prefix: awslib.String(cleanPrefix),
	})

	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx, reqOpts...)
		if err != nil {
			return fmt.Errorf("list S3 archive objects for %s: %w", cleanPrefix, err)
		}

		if len(page.Contents) == 0 {
			continue
		}

		objects := lo.Map(page.Contents, func(obj s3types.Object, _ int) s3types.ObjectIdentifier {
			return s3types.ObjectIdentifier{Key: obj.Key}
		})

		_, err = c.s3Client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: awslib.String(bucket),
			Delete: &s3types.Delete{
				Objects: objects,
				Quiet:   awslib.Bool(true),
			},
		}, reqOpts...)
		if err != nil {
			return fmt.Errorf("delete S3 archive objects for %s: %w", cleanPrefix, err)
		}
	}

	return nil
}

func buildPrefixSessionPolicy(bucket, cleanPrefix string) ([]byte, error) {
	policyDoc := map[string]any{
		"Version": "2012-10-17",
		"Statement": []map[string]any{
			{
				"Effect":   "Allow",
				"Action":   []string{"s3:ListBucket"},
				"Resource": "arn:aws:s3:::" + bucket,
				"Condition": map[string]any{
					"StringLike": map[string]any{
						"s3:prefix": []string{
							cleanPrefix,
							cleanPrefix + "/*",
						},
					},
				},
			},
			{
				"Effect": "Allow",
				"Action": []string{
					"s3:GetObject",
					"s3:PutObject",
					"s3:DeleteObject",
				},
				"Resource": "arn:aws:s3:::" + bucket + "/" + cleanPrefix + "/*",
			},
		},
	}

	policyJSON, err := json.Marshal(policyDoc)
	if err != nil {
		return nil, fmt.Errorf("marshal archive STS session policy: %w", err)
	}

	return policyJSON, nil
}

func sanitizeSessionName(s string) string {
	clean := invalidSessionNameChars.ReplaceAllString(s, "-")
	if len(clean) > maxRoleSessionNameSuffixLen {
		return clean[:maxRoleSessionNameSuffixLen]
	}

	return clean
}
