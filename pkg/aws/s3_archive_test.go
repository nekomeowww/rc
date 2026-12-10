package aws

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStaticS3ArchiveClientMintScopedCredentials(t *testing.T) {
	t.Parallel()

	client, err := NewStaticS3ArchiveClient(context.Background(), "garage", "http://s3.example.com:9000", "AKIAEXAMPLE", "secret-example")
	require.NoError(t, err)

	creds, err := client.MintScopedCredentials(context.Background(), "default", "cluster/ns/ws")
	require.NoError(t, err)
	assert.Equal(t, "AKIAEXAMPLE", creds.AccessKeyID)
	assert.Equal(t, "secret-example", creds.SecretAccessKey)
	assert.Empty(t, creds.SessionToken)
}

func TestSanitizeSessionName(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "cluster-ns-ws_1.test", sanitizeSessionName("cluster/ns/ws_1.test"))
	assert.Len(t, sanitizeSessionName("a/b/c/d/e/f/g/h/i/j/k/l/m/n/o/p/q/r/s/t/u/v/w/x/y/z/0/1/2/3/4"), 50)
}
