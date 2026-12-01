package envbuilder

import (
	"bytes"
	"context"
	"testing"
	"time"

	bkclient "github.com/moby/buildkit/client"
	"github.com/opencontainers/go-digest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/envspec"
)

const (
	testBaseImage         = DefaultProtoBuilderImage
	testBaseDigest        = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	testHitDigest         = "sha256:2222222222222222222222222222222222222222222222222222222222222222"
	testRegistryPrefix    = "registry.example.com/rc"
	testRepoName          = "demo"
	testPixiLock          = "pixi.lock"
	testFeatureGoRef      = "registry.example.com/features/go:1"
	testFeatureCommonRef  = "registry.example.com/features/common-utils:2"
	testOptVersion        = "version"
	testOptInstallGoTools = "installGoTools"
	testInstallScript     = "install.sh"
)

type fakeSolver struct {
	calls     []SolveRequest
	responses map[string]*SolveOutcome
	err       error
}

func (f *fakeSolver) Solve(_ context.Context, req SolveRequest) (*SolveOutcome, error) {
	f.calls = append(f.calls, req)
	if f.err != nil {
		return &SolveOutcome{
			FailedStep: &FailedStepDetail{
				Name:    "fake-step",
				Error:   f.err.Error(),
				LogTail: "error details",
			},
		}, f.err
	}
	if resp, ok := f.responses[req.TargetRef]; ok {
		return resp, nil
	}
	return &SolveOutcome{
		Digest: "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Steps: []BuildStepSummary{
			{
				Name:   "solve-" + req.Phase,
				Status: StepStatusCompleted,
			},
		},
		CacheStats: BuildCacheStats{
			TotalSteps: 1,
		},
	}, nil
}

func TestBuilderPreBuildHeadCacheHitShortCircuits(t *testing.T) {
	spec := &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		Base: envspec.BaseSpec{
			Image: testBaseImage,
		},
		Bake: &envspec.BakeSpec{
			PackageManager: pkgMgrAPT,
			Packages:       []string{"jq"},
		},
	}

	buildKey, err := spec.BuildKey(testBaseDigest, BuilderVersion)
	require.NoError(t, err)

	expectedRef := testRegistryPrefix + "/envs/" + testRepoName + ":bk-" + buildKey

	reg := &fakeRegistry{
		digests: map[string]string{
			testBaseImage: testBaseDigest,
		},
		heads: map[string]string{
			expectedRef: testHitDigest,
		},
	}
	solver := &fakeSolver{}

	b := NewBuilder(reg, solver)
	var progressBuf bytes.Buffer
	outcome, err := b.Build(context.Background(), BuildOptions{
		Spec: spec,
		Target: envspec.CompileTarget{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		RegistryPrefix: testRegistryPrefix,
		RepoName:       testRepoName,
		ProgressWriter: &progressBuf,
	})
	require.NoError(t, err)
	assert.True(t, outcome.CacheHit)
	assert.True(t, outcome.BuildResult.CacheStats.RegistryHeadHit)
	assert.Equal(
		t,
		testRegistryPrefix+"/envs/"+testRepoName+"@"+testHitDigest,
		outcome.ResolvedEnv.Image,
	)
	assert.Empty(t, solver.calls, "solver must not be called on registry HEAD hit")
	assert.Contains(t, reg.headCalls, expectedRef)
	assert.Contains(t, progressBuf.String(), `"cached":true`)
}

func TestBuilderCacheMissBuildsBakeAndSeparateOverlay(t *testing.T) {
	ctxDir := t.TempDir()
	spec := &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		Base: envspec.BaseSpec{
			Image: testBaseImage,
		},
		Bake: &envspec.BakeSpec{
			PackageManager: pkgMgrAPT,
			Packages:       []string{"curl"},
		},
		Overlays: []envspec.OverlayRef{
			{
				Name:     "ml",
				Kind:     envspec.OverlayKindPixi,
				LockPath: testPixiLock,
				Default:  true,
			},
		},
	}

	reg := &fakeRegistry{
		digests: map[string]string{
			testBaseImage: testBaseDigest,
		},
		heads: map[string]string{},
	}
	solver := &fakeSolver{}

	b := NewBuilder(reg, solver)
	outcome, err := b.Build(context.Background(), BuildOptions{
		Spec: spec,
		Target: envspec.CompileTarget{
			OS:      envspec.PlatformOSLinux,
			Arch:    envspec.PlatformArchAMD64,
			Flatten: false,
		},
		RegistryPrefix:  testRegistryPrefix,
		RepoName:        testRepoName,
		LocalContextDir: ctxDir,
		Push:            true,
		CacheExport:     true,
		CacheImport:     true,
	})
	require.NoError(t, err)
	assert.False(t, outcome.CacheHit)
	assert.Equal(t, BuildPhaseSucceeded, outcome.BuildResult.Phase)
	assert.False(t, outcome.ResolvedEnv.Flattened)
	require.Len(t, outcome.ResolvedEnv.Overlays, 1)
	assert.Equal(t, "/opt/rc/setups/ml", outcome.ResolvedEnv.Overlays[0].MountPath)
	require.Len(t, solver.calls, 2, "expected separate overlay solve and bake solve")
	assert.Contains(t, solver.calls[0].TargetRef, testRegistryPrefix+"/setups/ml:bk-")
	assert.Contains(t, solver.calls[1].TargetRef, testRegistryPrefix+"/envs/"+testRepoName+":bk-")
}

func TestBuilderFlattenFoldsOverlayIntoSingleSolve(t *testing.T) {
	ctxDir := t.TempDir()
	spec := &envspec.EnvSpec{
		SchemaVersion: envspec.SchemaVersionV1,
		Platform: envspec.PlatformSpec{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		Base: envspec.BaseSpec{
			Image: testBaseImage,
		},
		Overlays: []envspec.OverlayRef{
			{
				Name:     "ml",
				Kind:     envspec.OverlayKindPixi,
				LockPath: testPixiLock,
			},
		},
	}

	reg := &fakeRegistry{
		digests: map[string]string{
			testBaseImage: testBaseDigest,
		},
		heads: map[string]string{},
	}
	solver := &fakeSolver{}

	b := NewBuilder(reg, solver)
	outcome, err := b.Build(context.Background(), BuildOptions{
		Spec: spec,
		Target: envspec.CompileTarget{
			OS:      envspec.PlatformOSLinux,
			Arch:    envspec.PlatformArchAMD64,
			Flatten: true,
		},
		RegistryPrefix:  testRegistryPrefix,
		RepoName:        testRepoName,
		LocalContextDir: ctxDir,
	})
	require.NoError(t, err)
	assert.True(t, outcome.ResolvedEnv.Flattened)
	assert.Empty(t, outcome.ResolvedEnv.Overlays)
	require.Len(t, solver.calls, 1, "flatten mode should fold overlays into a single bake solve")
}

func TestBuildSolveOptZstdAndRegistryMaxCacheAndSecrets(t *testing.T) {
	req := SolveRequest{
		Compiled: &CompileResult{
			SecretIDs: []string{"my-secret"},
		},
		TargetRef:   testRegistryPrefix + "/envs/" + testRepoName + ":bk-1234",
		CacheRef:    testRegistryPrefix + "/cache/" + testRepoName,
		Push:        true,
		CacheExport: true,
		CacheImport: true,
		Secrets: map[string][]byte{
			"my-secret": []byte("super-secret-value"),
		},
	}

	opt, err := buildSolveOpt(req)
	require.NoError(t, err)
	assert.NotNil(t, opt.FrontendAttrs, "FrontendAttrs must be non-nil when cache export/import is enabled")
	require.Len(t, opt.Exports, 1)
	assert.Equal(t, bkclient.ExporterImage, opt.Exports[0].Type)
	assert.Equal(t, "zstd", opt.Exports[0].Attrs["compression"])
	assert.Equal(t, attrTrue, opt.Exports[0].Attrs["push"])

	require.Len(t, opt.CacheExports, 1)
	assert.Equal(t, "registry", opt.CacheExports[0].Type)
	assert.Equal(t, "max", opt.CacheExports[0].Attrs["mode"])
	assert.Equal(t, testRegistryPrefix+"/cache/"+testRepoName, opt.CacheExports[0].Attrs["ref"])

	require.Len(t, opt.CacheImports, 1)
	assert.Equal(t, "registry", opt.CacheImports[0].Type)
	assert.Len(t, opt.Session, 1, "expected secretsprovider session attachable")

	// Missing required secret returns error instead of silently proceeding.
	req.Secrets = nil
	_, err = buildSolveOpt(req)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "missing required build secret")
}

func TestStepTrackerIngestsSolveStatus(t *testing.T) {
	var buf bytes.Buffer
	tracker := newStepTracker("build_bake", NewProgressEmitter(&buf, nil))

	d1 := digest.FromString("vertex-1")
	d2 := digest.FromString("vertex-2")
	t0 := time.Now().UTC()
	t1 := t0.Add(250 * time.Millisecond)

	tracker.ingest(&bkclient.SolveStatus{
		Vertexes: []*bkclient.Vertex{
			{
				Digest:    d1,
				Name:      "apt-cache-hygiene",
				Started:   &t0,
				Completed: &t1,
				Cached:    true,
			},
			{
				Digest:    d2,
				Name:      "install-feature-go",
				Started:   &t0,
				Completed: &t1,
				Error:     "exit code 1",
			},
		},
		Logs: []*bkclient.VertexLog{
			{
				Vertex: d2,
				Data:   []byte("install.sh failed: missing curl\n"),
			},
		},
	})

	out := tracker.outcome()
	require.Len(t, out.Steps, 2)
	assert.Equal(t, StepStatusCached, out.Steps[0].Status)
	assert.Equal(t, StepStatusFailed, out.Steps[1].Status)
	assert.Equal(t, 1, out.CacheStats.CachedSteps)
	assert.Equal(t, 2, out.CacheStats.TotalSteps)
	require.NotNil(t, out.FailedStep)
	assert.Equal(t, "install-feature-go", out.FailedStep.Name)
	assert.Contains(t, out.FailedStep.LogTail, "missing curl")
}
