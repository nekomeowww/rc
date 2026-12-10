package aws

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewS3ArchiveClientWithStaticCredentials(t *testing.T) {
	t.Parallel()

	client, err := NewS3ArchiveClient(
		context.Background(),
		WithRegion("garage"),
		WithEndpoint("http://s3.example.com:9000"),
		WithStaticCredentials("AKIAEXAMPLE", "secret-example"),
	)
	require.NoError(t, err)

	creds, err := client.MintScopedCredentials(context.Background(), "default", "cluster/ns/ws")
	require.NoError(t, err)
	assert.Equal(t, "AKIAEXAMPLE", creds.AccessKeyID)
	assert.Equal(t, "secret-example", creds.SecretAccessKey)
	assert.Empty(t, creds.SessionToken)
}

func TestBuildPrefixSessionPolicy(t *testing.T) {
	t.Parallel()

	raw, err := buildPrefixSessionPolicy("example-bucket", "cluster/ns/ws")
	require.NoError(t, err)
	assert.Contains(t, string(raw), "arn:aws:s3:::example-bucket/cluster/ns/ws/*")
	assert.Contains(t, string(raw), "cluster/ns/ws/*")
}

func TestSanitizeSessionName(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "cluster-ns-ws_1.test", sanitizeSessionName("cluster/ns/ws_1.test"))
	assert.Len(t, sanitizeSessionName("a/b/c/d/e/f/g/h/i/j/k/l/m/n/o/p/q/r/s/t/u/v/w/x/y/z/0/1/2/3/4"), maxRoleSessionNameSuffixLen)
}
