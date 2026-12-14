package aws

import (
	"context"
	"testing"
	"time"

	awslib "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	ststypes "github.com/aws/aws-sdk-go-v2/service/sts/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeSTSClient struct {
	lastInput  *sts.AssumeRoleInput
	expiration time.Time
}

func (f *fakeSTSClient) AssumeRole(_ context.Context, params *sts.AssumeRoleInput, _ ...func(*sts.Options)) (*sts.AssumeRoleOutput, error) {
	f.lastInput = params

	return &sts.AssumeRoleOutput{
		Credentials: &ststypes.Credentials{
			AccessKeyId:     awslib.String("ASIAEXAMPLE"),
			SecretAccessKey: awslib.String("secret-example"),
			SessionToken:    awslib.String("session-token-example"),
			Expiration:      awslib.Time(f.expiration),
		},
	}, nil
}

func TestNewS3ArchiveClientWithStaticCredentials(t *testing.T) {
	t.Parallel()

	client, err := NewS3ArchiveClient(
		context.Background(),
		WithRegion("garage"),
		WithEndpoint("http://s3.example.com:9000"),
		WithStaticCredentials("AKIAEXAMPLE", "secret-example"),
	)
	require.NoError(t, err)

	creds, err := client.MintScopedCredentials(context.Background(), "default", "cluster/ns/ws", 0)
	require.NoError(t, err)
	assert.Equal(t, "AKIAEXAMPLE", creds.AccessKeyID)
	assert.Equal(t, "secret-example", creds.SecretAccessKey)
	assert.Empty(t, creds.SessionToken)
	assert.True(t, creds.Expiration.IsZero())
}

func TestMintScopedCredentialsSTSDurationAndExpiration(t *testing.T) {
	t.Parallel()

	t.Run("DefaultDurationIs3600Seconds", func(t *testing.T) {
		t.Parallel()

		expiresAt := time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)
		fakeSTS := &fakeSTSClient{expiration: expiresAt}
		client := &S3ArchiveClient{
			accessRoleARN: "arn:aws:iam::123456789012:role/example-archive",
			stsClient:     fakeSTS,
		}

		creds, err := client.MintScopedCredentials(context.Background(), "example-bucket", "cluster/ns/ws", 0)
		require.NoError(t, err)
		require.NotNil(t, fakeSTS.lastInput)
		require.NotNil(t, fakeSTS.lastInput.DurationSeconds)
		assert.Equal(t, int32(3600), *fakeSTS.lastInput.DurationSeconds)
		assert.Equal(t, "ASIAEXAMPLE", creds.AccessKeyID)
		assert.Equal(t, "secret-example", creds.SecretAccessKey)
		assert.Equal(t, "session-token-example", creds.SessionToken)
		assert.Equal(t, expiresAt, creds.Expiration)
	})

	t.Run("PerCallSessionDurationOverridesClientDefault", func(t *testing.T) {
		t.Parallel()

		expiresAt := time.Date(2026, 12, 14, 17, 0, 0, 0, time.UTC)
		fakeSTS := &fakeSTSClient{expiration: expiresAt}
		client := &S3ArchiveClient{
			accessRoleARN:          "arn:aws:iam::123456789012:role/example-archive",
			sessionDurationSeconds: 3600,
			stsClient:              fakeSTS,
		}

		creds, err := client.MintScopedCredentials(context.Background(), "example-bucket", "cluster/ns/ws", 2*time.Hour)
		require.NoError(t, err)
		require.NotNil(t, fakeSTS.lastInput)
		require.NotNil(t, fakeSTS.lastInput.DurationSeconds)
		assert.Equal(t, int32(7200), *fakeSTS.lastInput.DurationSeconds)
		assert.Equal(t, expiresAt, creds.Expiration)
	})

	t.Run("CustomSessionDurationOption", func(t *testing.T) {
		t.Parallel()

		expiresAt := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)
		fakeSTS := &fakeSTSClient{expiration: expiresAt}
		client, err := NewS3ArchiveClient(
			context.Background(),
			WithRegion("us-east-2"),
			WithAccessRoleARN("arn:aws:iam::123456789012:role/example-archive"),
			WithSessionDuration(2*time.Hour),
		)
		require.NoError(t, err)

		client.stsClient = fakeSTS

		creds, err := client.MintScopedCredentials(context.Background(), "example-bucket", "cluster/ns/ws", 0)
		require.NoError(t, err)
		require.NotNil(t, fakeSTS.lastInput)
		require.NotNil(t, fakeSTS.lastInput.DurationSeconds)
		assert.Equal(t, int32(7200), *fakeSTS.lastInput.DurationSeconds)
		assert.Equal(t, expiresAt, creds.Expiration)
	})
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
