package workspaces

import (
	"context"
	"time"

	pkgaws "github.com/nekomeowww/rc/pkg/aws"
)

// AWSStorageArchiveClient adapts pkg/aws.S3ArchiveClient to the Workspace
// controller's StorageArchiveClient interface.
type AWSStorageArchiveClient struct {
	client *pkgaws.S3ArchiveClient
}

// NewAWSStorageArchiveClient initializes an S3 archive client via pkg/aws
// functional options.
func NewAWSStorageArchiveClient(ctx context.Context, opts ...pkgaws.S3ArchiveClientOption) (*AWSStorageArchiveClient, error) {
	client, err := pkgaws.NewS3ArchiveClient(ctx, opts...)
	if err != nil {
		return nil, err
	}

	return &AWSStorageArchiveClient{client: client}, nil
}

// MintScopedCredentials mints prefix-scoped S3 credentials via pkg/aws.
func (c *AWSStorageArchiveClient) MintScopedCredentials(ctx context.Context, bucket, _, prefix string, sessionDuration time.Duration) (*ArchiveCredentials, error) {
	creds, err := c.client.MintScopedCredentials(ctx, bucket, prefix, sessionDuration)
	if err != nil {
		return nil, err
	}

	return &ArchiveCredentials{
		AccessKeyID:     creds.AccessKeyID,
		SecretAccessKey: creds.SecretAccessKey,
		SessionToken:    creds.SessionToken,
		Expiration:      creds.Expiration,
	}, nil
}

// DeletePrefix deletes every S3 object under the Workspace's archive prefix.
func (c *AWSStorageArchiveClient) DeletePrefix(ctx context.Context, bucket, region, prefix string) error {
	return c.client.DeletePrefix(ctx, bucket, region, prefix)
}
