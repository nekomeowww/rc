package registry

import (
	"bytes"
	"context"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/types"
	ocispecs "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	enctar "github.com/nekomeowww/rc/enva/pkg/encoding/tar"
)

const (
	testOSLinux   = "linux"
	testArchARM64 = "arm64"
	testJQPath    = "usr/bin/jq"
	testJQBinary  = "jq-binary"
	testLabelKey  = "io.example.label"
)

func newTestRegistry(t *testing.T) string {
	t.Helper()

	server := httptest.NewServer(registry.New())
	t.Cleanup(server.Close)

	return strings.TrimPrefix(server.URL, "http://")
}

// pushBase pushes a one-layer OCI image with PATH and HOME set and returns
// its digest-pinned reference.
func pushBase(t *testing.T, ref string, arch string) (v1.Image, string) {
	t.Helper()

	img, err := random.Image(64, 1)
	require.NoError(t, err)

	img = mutate.MediaType(img, types.OCIManifestSchema1)
	img = mutate.ConfigMediaType(img, types.OCIConfigJSON)
	cfg, err := img.ConfigFile()
	require.NoError(t, err)

	cfg = cfg.DeepCopy()
	cfg.OS = testOSLinux
	cfg.Architecture = arch
	cfg.Config.Env = []string{
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"HOME=/root",
	}
	cfg.Config.User = "root"
	img, err = mutate.ConfigFile(img, cfg)
	require.NoError(t, err)

	parsed, err := name.ParseReference(ref)
	require.NoError(t, err)
	require.NoError(t, remote.Write(parsed, img))
	digest, err := img.Digest()
	require.NoError(t, err)

	return img, parsed.Context().String() + "@" + digest.String()
}

func layerTar(t *testing.T, files map[string]string) func() (io.ReadCloser, error) {
	t.Helper()

	var buf bytes.Buffer

	require.NoError(t, enctar.WriteFiles(&buf, files))

	return func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(buf.Bytes())), nil
	}
}

// newTestClient returns a Client of opts, failing t when New fails.
func newTestClient(t *testing.T, opts ...Option) *Client {
	t.Helper()

	client, err := New(opts...)
	require.NoError(t, err)

	return client
}

func pulled(t *testing.T, ref string) v1.Image {
	t.Helper()

	parsed, err := name.ParseReference(ref)
	require.NoError(t, err)
	img, err := remote.Image(parsed)
	require.NoError(t, err)

	return img
}

func TestAppendAndPush(t *testing.T) {
	t.Parallel()

	t.Run("adds the layer and merges the config", func(t *testing.T) {
		t.Parallel()

		host := newTestRegistry(t)
		base, baseRef := pushBase(t, host+"/library/base:1", "amd64")
		target := host + "/rc/envs/app:bk-123"

		var updates []v1.Update

		client := newTestClient(t, WithInsecure())
		digest, err := client.AppendAndPush(context.Background(), PushRequest{
			BaseRef:   baseRef,
			TargetRef: target,
			Platform: ocispecs.Platform{
				OS:           testOSLinux,
				Architecture: "amd64",
			},
			Layer: layerTar(t, map[string]string{
				testJQPath: testJQBinary,
			}),
			Env: map[string]string{
				"NODE_HOME": "/usr/local/node",
				"HOME":      "/home/agent",
			},
			User:       "1000:1000",
			WorkingDir: "/workspace",
			Progress: func(update v1.Update) {
				updates = append(updates, update)
			},
		})
		require.NoError(t, err)
		require.NotEmpty(t, updates, "the push reports its progress")
		last := updates[len(updates)-1]
		assert.Positive(t, last.Total)
		assert.Equal(t, last.Total, last.Complete)

		img := pulled(t, target)
		got, err := img.Digest()
		require.NoError(t, err)
		assert.Equal(t, got.String(), digest)

		baseLayers, err := base.Layers()
		require.NoError(t, err)
		layers, err := img.Layers()
		require.NoError(t, err)
		require.Len(t, layers, len(baseLayers)+1)
		mt, err := layers[len(layers)-1].MediaType()
		require.NoError(t, err)
		assert.Equal(t, types.OCILayer, mt)

		rc, err := layers[len(layers)-1].Uncompressed()
		require.NoError(t, err)
		entries, err := enctar.ReadEntries(rc)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{
			testJQPath: testJQBinary,
		}, entries)
		require.NoError(t, rc.Close())

		cfg, err := img.ConfigFile()
		require.NoError(t, err)
		assert.Equal(t, []string{
			"PATH=/usr/local/bin:/usr/bin:/bin",
			"HOME=/home/agent",
			"NODE_HOME=/usr/local/node",
		}, cfg.Config.Env)
		assert.Equal(t, "1000:1000", cfg.Config.User)
		assert.Equal(t, "/workspace", cfg.Config.WorkingDir)
		assert.Equal(t, "amd64", cfg.Architecture)
	})

	t.Run("picks the platform from an index", func(t *testing.T) {
		t.Parallel()

		host := newTestRegistry(t)
		amd, _ := pushBase(t, host+"/library/base:amd64", "amd64")
		arm, _ := pushBase(t, host+"/library/base:arm64", testArchARM64)
		index := mutate.AppendManifests(
			mutate.IndexMediaType(empty.Index, types.OCIImageIndex),
			mutate.IndexAddendum{
				Add: amd,
				Descriptor: v1.Descriptor{
					Platform: &v1.Platform{
						OS:           testOSLinux,
						Architecture: "amd64",
					},
				},
			},
			mutate.IndexAddendum{
				Add: arm,
				Descriptor: v1.Descriptor{
					Platform: &v1.Platform{
						OS:           testOSLinux,
						Architecture: testArchARM64,
					},
				},
			},
		)
		indexRef, err := name.ParseReference(host + "/library/base:multi")
		require.NoError(t, err)
		require.NoError(t, remote.WriteIndex(indexRef, index))
		indexDigest, err := index.Digest()
		require.NoError(t, err)

		target := host + "/rc/envs/app:bk-arm"
		client := newTestClient(t, WithInsecure())
		_, err = client.AppendAndPush(context.Background(), PushRequest{
			BaseRef:   host + "/library/base@" + indexDigest.String(),
			TargetRef: target,
			Platform: ocispecs.Platform{
				OS:           testOSLinux,
				Architecture: testArchARM64,
			},
			Layer: layerTar(t, map[string]string{
				"etc/marker": "arm",
			}),
		})
		require.NoError(t, err)

		cfg, err := pulled(t, target).ConfigFile()
		require.NoError(t, err)
		assert.Equal(t, testArchARM64, cfg.Architecture)
	})

	t.Run("builds a single-layer image without a base", func(t *testing.T) {
		t.Parallel()

		host := newTestRegistry(t)
		target := host + "/rc/setups/py:bk-1"
		client := newTestClient(t, WithInsecure())
		_, err := client.AppendAndPush(context.Background(), PushRequest{
			TargetRef: target,
			Platform: ocispecs.Platform{
				OS:           testOSLinux,
				Architecture: testArchARM64,
			},
			Layer: layerTar(t, map[string]string{
				".pixi/envs/default/bin/python": "python",
			}),
			Labels: map[string]string{
				testLabelKey: `{"name":"py"}`,
			},
		})
		require.NoError(t, err)

		img := pulled(t, target)
		layers, err := img.Layers()
		require.NoError(t, err)
		assert.Len(t, layers, 1)

		mt, err := img.MediaType()
		require.NoError(t, err)
		assert.Equal(t, types.OCIManifestSchema1, mt)

		cfg, err := img.ConfigFile()
		require.NoError(t, err)
		assert.Equal(t, testArchARM64, cfg.Architecture)
		assert.JSONEq(t, `{"name":"py"}`, cfg.Config.Labels[testLabelKey])
	})
}
