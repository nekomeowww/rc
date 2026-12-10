package workspaces

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	s3types "github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

const archiveSessionDurationSeconds = int32(900)

// AWSStorageArchiveClient mints prefix-scoped STS credentials for archive Jobs
// and restore initContainers and deletes S3 prefixes when Workspaces are removed.
type AWSStorageArchiveClient struct {
	accessRoleARN   string
	defaultRegion   string
	staticAccessKey string
	staticSecretKey string
	stsClient       *sts.Client
	s3Client        *s3.Client
}

// NewAWSStorageArchiveClient initializes an STS/S3 client from the ambient AWS
// credentials (such as EKS Pod Identity on rc-controller-manager).
func NewAWSStorageArchiveClient(ctx context.Context, region, accessRoleARN string) (*AWSStorageArchiveClient, error) {
	opts := []func(*awsconfig.LoadOptions) error{}
	if region != "" {
		opts = append(opts, awsconfig.WithRegion(region))
	}

	cfg, err := awsconfig.LoadDefaultConfig(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("load AWS config for storage archive: %w", err)
	}

	return &AWSStorageArchiveClient{
		accessRoleARN: accessRoleARN,
		defaultRegion: region,
		stsClient:     sts.NewFromConfig(cfg),
		s3Client:      s3.NewFromConfig(cfg),
	}, nil
}

// NewStaticStorageArchiveClient initializes an S3-compatible archive client
// backed by static credentials (for local/self-hosted S3 stores such as Garage
// or MinIO that do not provide AWS STS AssumeRole).
func NewStaticStorageArchiveClient(ctx context.Context, region, endpoint, accessKeyID, secretAccessKey string) (*AWSStorageArchiveClient, error) {
	if region == "" {
		region = "us-east-1"
	}

	cfg, err := awsconfig.LoadDefaultConfig(
		ctx,
		awsconfig.WithRegion(region),
		awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider(accessKeyID, secretAccessKey, "")),
	)
	if err != nil {
		return nil, fmt.Errorf("load static S3 config for storage archive: %w", err)
	}

	s3Opts := []func(*s3.Options){}

	if endpoint != "" {
		endpointURL := endpoint
		if !strings.HasPrefix(endpointURL, "http://") && !strings.HasPrefix(endpointURL, "https://") {
			endpointURL = "https://" + endpointURL
		}

		s3Opts = append(s3Opts, func(o *s3.Options) {
			o.BaseEndpoint = aws.String(endpointURL)
			o.UsePathStyle = true
		})
	}

	return &AWSStorageArchiveClient{
		defaultRegion:   region,
		staticAccessKey: accessKeyID,
		staticSecretKey: secretAccessKey,
		s3Client:        s3.NewFromConfig(cfg, s3Opts...),
	}, nil
}

// MintScopedCredentials assumes the configured access role with an inline
// session policy restricting all S3 access to the single Workspace prefix.
// When configured with static credentials for S3-compatible endpoints, it
// returns the static key pair directly.
func (c *AWSStorageArchiveClient) MintScopedCredentials(ctx context.Context, bucket, _, prefix string) (*ArchiveCredentials, error) {
	if c.accessRoleARN == "" && c.staticAccessKey != "" && c.staticSecretKey != "" {
		return &ArchiveCredentials{
			AccessKeyID:     c.staticAccessKey,
			SecretAccessKey: c.staticSecretKey,
		}, nil
	}

	if c.accessRoleARN == "" {
		return nil, errors.New("archive access role ARN is required")
	}

	cleanPrefix := strings.Trim(prefix, "/")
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
				"Resource": fmt.Sprintf("arn:aws:s3:::%s/%s/*", bucket, cleanPrefix),
			},
		},
	}

	policyJSON, err := json.Marshal(policyDoc)
	if err != nil {
		return nil, fmt.Errorf("marshal archive STS session policy: %w", err)
	}

	sessionName := "rc-archive-" + sanitizeSessionName(cleanPrefix)
	duration := archiveSessionDurationSeconds

	out, err := c.stsClient.AssumeRole(ctx, &sts.AssumeRoleInput{
		RoleArn:         aws.String(c.accessRoleARN),
		RoleSessionName: aws.String(sessionName),
		DurationSeconds: &duration,
		Policy:          aws.String(string(policyJSON)),
	})
	if err != nil {
		return nil, fmt.Errorf("assume workspace archive access role: %w", err)
	}

	if out.Credentials == nil {
		return nil, errors.New("STS AssumeRole returned nil credentials")
	}

	return &ArchiveCredentials{
		AccessKeyID:     aws.ToString(out.Credentials.AccessKeyId),
		SecretAccessKey: aws.ToString(out.Credentials.SecretAccessKey),
		SessionToken:    aws.ToString(out.Credentials.SessionToken),
	}, nil
}

// DeletePrefix deletes every S3 object under the Workspace's kopia prefix.
func (c *AWSStorageArchiveClient) DeletePrefix(ctx context.Context, bucket, _, prefix string) error {
	cleanPrefix := strings.Trim(prefix, "/") + "/"
	paginator := s3.NewListObjectsV2Paginator(c.s3Client, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket),
		Prefix: aws.String(cleanPrefix),
	})

	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return fmt.Errorf("list S3 archive objects for %s: %w", cleanPrefix, err)
		}

		if len(page.Contents) == 0 {
			continue
		}

		objects := make([]s3types.ObjectIdentifier, 0, len(page.Contents))
		for _, obj := range page.Contents {
			objects = append(objects, s3types.ObjectIdentifier{Key: obj.Key})
		}

		_, err = c.s3Client.DeleteObjects(ctx, &s3.DeleteObjectsInput{
			Bucket: aws.String(bucket),
			Delete: &s3types.Delete{
				Objects: objects,
				Quiet:   aws.Bool(true),
			},
		})
		if err != nil {
			return fmt.Errorf("delete S3 archive objects for %s: %w", cleanPrefix, err)
		}
	}

	return nil
}

// StorageArchiveConfigFromEnv loads cluster-level archive defaults from
// RC_ARCHIVE_* environment variables.
func StorageArchiveConfigFromEnv() StorageArchiveConfig {
	cfg := StorageArchiveConfig{
		ClusterName:           os.Getenv("RC_ARCHIVE_CLUSTER_NAME"),
		DefaultBucket:         os.Getenv("RC_ARCHIVE_S3_BUCKET"),
		DefaultRegion:         os.Getenv("RC_ARCHIVE_AWS_REGION"),
		Endpoint:              os.Getenv("RC_ARCHIVE_S3_ENDPOINT"),
		DisableTLS:            strings.EqualFold(os.Getenv("RC_ARCHIVE_S3_DISABLE_TLS"), "true"),
		AccessRoleARN:         os.Getenv("RC_ARCHIVE_ACCESS_ROLE_ARN"),
		StaticAccessKeyID:     os.Getenv("RC_ARCHIVE_STATIC_ACCESS_KEY_ID"),
		StaticSecretAccessKey: os.Getenv("RC_ARCHIVE_STATIC_SECRET_ACCESS_KEY"),
		KopiaImage:            os.Getenv("RC_ARCHIVE_KOPIA_IMAGE"),
		HoldImage:             os.Getenv("RC_ARCHIVE_HOLD_IMAGE"),
		RepoPasswordSecret:    os.Getenv("RC_ARCHIVE_REPO_PASSWORD_SECRET"),
	}
	if raw := os.Getenv("RC_ARCHIVE_AFTER_SUSPENDED"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err == nil {
			cfg.DefaultAfterSuspended = d
		}
	}

	return cfg
}

func sanitizeSessionName(s string) string {
	var b strings.Builder

	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}

		if b.Len() >= 50 {
			break
		}
	}

	return b.String()
}
