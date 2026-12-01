package envbuilder

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/nekomeowww/rc/pkg/envspec"
)

const (
	testScopeA = "team-a"
	testScopeB = "team-b"
)

func newScopeTestSpec() *envspec.EnvSpec {
	return &envspec.EnvSpec{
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
}

func buildInScope(t *testing.T, reg *fakeRegistry, solver *fakeSolver, scope string) *BuildOutcome {
	t.Helper()

	outcome, err := NewBuilder(reg, solver).Build(context.Background(), BuildOptions{
		Spec: newScopeTestSpec(),
		Target: envspec.CompileTarget{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		RegistryPrefix: testRegistryPrefix,
		RepoName:       testRepoName,
		CacheScope:     scope,
		CacheExport:    true,
		CacheImport:    true,
	})
	require.NoError(t, err)

	return outcome
}

func TestBuilderCacheScopeDoesNotReuseAnotherScopesArtifact(t *testing.T) {
	// Scope A already pushed an artifact for this exact spec.
	ownerReg := &fakeRegistry{
		digests: map[string]string{
			testBaseImage: testBaseDigest,
		},
	}
	buildInScope(t, ownerReg, &fakeSolver{}, testScopeA)
	require.NotEmpty(t, ownerReg.headCalls)
	scopeATag := ownerReg.headCalls[0]

	reg := &fakeRegistry{
		digests: map[string]string{
			testBaseImage: testBaseDigest,
		},
		heads: map[string]string{
			scopeATag: testHitDigest,
		},
	}
	solver := &fakeSolver{}

	outcome := buildInScope(t, reg, solver, testScopeB)

	assert.False(t, outcome.CacheHit)
	assert.NotEmpty(t, solver.calls, "scope B must build instead of reusing scope A's artifact")
	assert.NotContains(t, reg.headCalls, scopeATag)
}

func TestBuilderCacheScopeTagsRegistryCacheRef(t *testing.T) {
	reg := &fakeRegistry{
		digests: map[string]string{
			testBaseImage: testBaseDigest,
		},
	}
	solver := &fakeSolver{}

	buildInScope(t, reg, solver, testScopeA)

	require.NotEmpty(t, solver.calls)
	for _, call := range solver.calls {
		assert.True(
			t,
			strings.HasSuffix(call.CacheRef, ":scope-"+CacheScopeKey(testScopeA)),
			call.CacheRef,
		)
	}
}

func TestCompileBakeLLBScopesCacheMounts(t *testing.T) {
	compiled, err := CompileBakeLLB(
		newScopeTestSpec(),
		envspec.CompileTarget{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		},
		CompileBakeOptions{
			CacheScope: testScopeA,
		},
	)
	require.NoError(t, err)

	var cacheIDs []string
	for _, op := range unmarshalLLBOps(t, compiled.State) {
		exec := op.GetExec()
		if exec == nil {
			continue
		}
		for _, mount := range exec.GetMounts() {
			if mount.GetCacheOpt() != nil {
				cacheIDs = append(cacheIDs, mount.GetCacheOpt().GetID())
			}
		}
	}

	require.NotEmpty(t, cacheIDs)
	for _, id := range cacheIDs {
		assert.True(t, strings.HasSuffix(id, "-"+CacheScopeKey(testScopeA)), id)
	}
}

func TestCacheScopeKeyIsStableAndBounded(t *testing.T) {
	assert.Equal(t, CacheScopeKey(testScopeA), CacheScopeKey(testScopeA))
	assert.NotEqual(t, CacheScopeKey(testScopeA), CacheScopeKey(testScopeB))
	assert.Len(t, CacheScopeKey("user/with:odd chars and a very long tenant identifier"), 16)
	assert.Empty(t, CacheScopeKey(""))
}
