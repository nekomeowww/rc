package workspaces

import (
	"context"
	"os"
	"strings"
	"time"

	pkgaws "github.com/nekomeowww/rc/pkg/aws"
)

// AWSStorageArchiveClient adapts pkg/aws.S3ArchiveClient to the Workspace
// controller's StorageArchiveClient interface.
type AWSStorageArchiveClient struct {
	client *pkgaws.S3ArchiveClient
}

// NewAWSStorageArchiveClient initializes an STS/S3 client from ambient AWS
// credentials (such as EKS Pod Identity on rc-controller-manager).
func NewAWSStorageArchiveClient(ctx context.Context, region, accessRoleARN string) (*AWSStorageArchiveClient, error) {
	client, err := pkgaws.NewS3ArchiveClient(ctx, region, accessRoleARN)
	if err != nil {
		return nil, err
	}

	return &AWSStorageArchiveClient{client: client}, nil
}

// NewStaticStorageArchiveClient initializes an S3-compatible archive client
// backed by static credentials (for self-hosted S3 stores such as Garage or
// MinIO).
func NewStaticStorageArchiveClient(ctx context.Context, region, endpoint, accessKeyID, secretAccessKey string) (*AWSStorageArchiveClient, error) {
	client, err := pkgaws.NewStaticS3ArchiveClient(ctx, region, endpoint, accessKeyID, secretAccessKey)
	if err != nil {
		return nil, err
	}

	return &AWSStorageArchiveClient{client: client}, nil
}

// MintScopedCredentials mints prefix-scoped S3 credentials via pkg/aws.
func (c *AWSStorageArchiveClient) MintScopedCredentials(ctx context.Context, bucket, _, prefix string) (*ArchiveCredentials, error) {
	creds, err := c.client.MintScopedCredentials(ctx, bucket, prefix)
	if err != nil {
		return nil, err
	}

	return &ArchiveCredentials{
		AccessKeyID:     creds.AccessKeyID,
		SecretAccessKey: creds.SecretAccessKey,
		SessionToken:    creds.SessionToken,
	}, nil
}

// DeletePrefix deletes every S3 object under the Workspace's archive prefix.
func (c *AWSStorageArchiveClient) DeletePrefix(ctx context.Context, bucket, _, prefix string) error {
	return c.client.DeletePrefix(ctx, bucket, prefix)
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
