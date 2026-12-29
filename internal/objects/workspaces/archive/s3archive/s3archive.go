/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package s3archive implements archive.Client on S3 and AWS STS. It is
// the only storage archive package that links the AWS SDK, so packages that
// only plan archives, and the binaries that link them, do not.
package s3archive

import (
	"context"
	"fmt"
	"time"

	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	pkgaws "github.com/nekomeowww/rc/pkg/aws"
)

// Client adapts pkg/aws.S3ArchiveClient to archiveobj.Client.
type Client struct {
	client *pkgaws.S3ArchiveClient
}

// New initializes an S3 archive client via pkg/aws functional options.
func New(ctx context.Context, opts ...pkgaws.S3ArchiveClientOption) (*Client, error) {
	client, err := pkgaws.NewS3ArchiveClient(ctx, opts...)
	if err != nil {
		return nil, err
	}

	return &Client{client: client}, nil
}

// NewClientFromConfig builds the S3 archive Client configured by cfg, or
// returns (nil, nil) when cfg configures no archive credential source.
func NewClientFromConfig(ctx context.Context, cfg archiveobj.Config) (*Client, error) {
	auth, err := cfg.ResolveAuth()
	if err != nil {
		return nil, err
	}

	if auth == nil {
		return nil, nil
	}

	opts := []pkgaws.S3ArchiveClientOption{
		pkgaws.WithRegion(auth.Region),
	}
	if auth.EndpointURL != "" {
		opts = append(opts, pkgaws.WithEndpoint(auth.EndpointURL))
	}

	switch auth.Mode {
	case archiveobj.AuthModeRole:
		opts = append(opts, pkgaws.WithAccessRoleARN(auth.AccessRoleARN))
		if auth.SessionDuration > 0 {
			opts = append(opts, pkgaws.WithSessionDuration(auth.SessionDuration))
		}
	case archiveobj.AuthModeStatic:
		opts = append(opts, pkgaws.WithStaticCredentials(auth.AccessKeyID, auth.SecretAccessKey))
	default:
		return nil, fmt.Errorf("unsupported storage archive auth mode %q", auth.Mode)
	}

	return New(ctx, opts...)
}

// MintScopedCredentials mints prefix-scoped S3 credentials via pkg/aws.
func (c *Client) MintScopedCredentials(ctx context.Context, bucket, _, prefix string, sessionDuration time.Duration) (*archiveobj.Credentials, error) {
	creds, err := c.client.MintScopedCredentials(ctx, bucket, prefix, sessionDuration)
	if err != nil {
		return nil, err
	}

	return &archiveobj.Credentials{
		AccessKeyID:     creds.AccessKeyID,
		SecretAccessKey: creds.SecretAccessKey,
		SessionToken:    creds.SessionToken,
		Expiration:      creds.Expiration,
	}, nil
}

// DeletePrefix deletes every S3 object under the Workspace's archive prefix.
func (c *Client) DeletePrefix(ctx context.Context, bucket, region, prefix string) error {
	return c.client.DeletePrefix(ctx, bucket, region, prefix)
}
