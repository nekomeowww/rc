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

package managerconfig

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/nekomeowww/rc/pkg/cfval"
)

const (
	testNSProd             = "prod-1"
	testNSCanary           = "canary-1"
	testNSTenant           = "tenant-1"
	testWSFirst            = "ws-1"
	testRuntimeClassKata   = "kata-example"
	testRuntimeClassGVisor = "gvisor"
)

func TestRolloutDeterministicMonotonicBucketing(t *testing.T) {
	t.Parallel()

	evalAt := func(pct int) map[string]bool {
		defaultFS := string(corev1.PersistentVolumeFilesystem)
		spec := RolloutSpec[string]{
			Default: &defaultFS,
			Rules: []RolloutRule[string]{
				{
					Name:       "gradual",
					Percentage: &pct,
					BucketBy:   "workspace.uid",
					Value:      string(corev1.PersistentVolumeBlock),
				},
			},
		}

		enrolled := make(map[string]bool, 500)

		for i := range 500 {
			uid := fmt.Sprintf("ws-uid-%04d", i)
			d := spec.Evaluate(string(RolloutFlagHomeVolumeMode), EvalContext{Namespace: "tenant-a", Name: uid, UID: uid})
			enrolled[uid] = d.ToValue() == string(corev1.PersistentVolumeBlock)
		}

		return enrolled
	}

	p0 := evalAt(0)
	p10 := evalAt(10)
	p25 := evalAt(25)
	p50 := evalAt(50)
	p100 := evalAt(100)

	countTrue := func(m map[string]bool) int {
		n := 0

		for _, v := range m {
			if v {
				n++
			}
		}

		return n
	}

	assert.Zero(t, countTrue(p0), "0% enrolls nobody")
	assert.Equal(t, 500, countTrue(p100), "100% enrolls everybody")
	assert.Greater(t, countTrue(p10), 20, "10% enrolls roughly 50/500")
	assert.Less(t, countTrue(p10), 85, "10% enrolls roughly 50/500")

	for uid, in10 := range p10 {
		if in10 {
			assert.True(t, p25[uid], "monotonicity: 10%% cohort must stay enrolled at 25%% (%s)", uid)
			assert.True(t, p50[uid], "monotonicity: 10%% cohort must stay enrolled at 50%% (%s)", uid)
		}

		if p25[uid] {
			assert.True(t, p50[uid], "monotonicity: 25%% cohort must stay enrolled at 50%% (%s)", uid)
		}
	}
}

func TestRolloutCohortTargetingAndBucketKeys(t *testing.T) {
	t.Parallel()

	const (
		modeBlock = string(corev1.PersistentVolumeBlock)
		modeFS    = string(corev1.PersistentVolumeFilesystem)
	)

	pct100 := 100
	defaultFS := modeFS
	spec := RolloutSpec[string]{
		Default: &defaultFS,
		Rules: []RolloutRule[string]{
			{
				Name:            "canary-ns",
				MatchNamespaces: []string{"canary-*", "dev-*"},
				Value:           modeBlock,
			},
			{
				Name:        "opt-in-label",
				MatchLabels: map[string]string{"rc.ayaka.io/storage-tier": "fast"},
				Value:       modeBlock,
			},
			{
				Name:             "opt-in-annotation",
				MatchAnnotations: map[string]string{"rc.ayaka.io/canary": "true"},
				Percentage:       &pct100,
				BucketBy:         "label:tenant",
				Value:            modeBlock,
			},
		},
	}

	t.Run("NamespaceGlobMatch", func(t *testing.T) {
		t.Parallel()

		d := spec.Evaluate(string(RolloutFlagHomeVolumeMode), EvalContext{Namespace: "canary-team-1", Name: testWSFirst})
		assert.Equal(t, modeBlock, d.ToValue())
		assert.Equal(t, "canary-ns", d.MatchedRule())
		assert.Equal(t, -1, d.Bucket())
	})

	t.Run("LabelMatch", func(t *testing.T) {
		t.Parallel()

		d := spec.Evaluate(string(RolloutFlagHomeVolumeMode), EvalContext{
			Namespace: testNSProd,
			Name:      "ws-2",
			Labels:    map[string]string{"rc.ayaka.io/storage-tier": "fast"},
		})
		assert.Equal(t, modeBlock, d.ToValue())
		assert.Equal(t, "opt-in-label", d.MatchedRule())
	})

	t.Run("AnnotationMatch", func(t *testing.T) {
		t.Parallel()

		d := spec.Evaluate(string(RolloutFlagHomeVolumeMode), EvalContext{
			Namespace:   testNSProd,
			Name:        "ws-3",
			Labels:      map[string]string{"tenant": "acme"},
			Annotations: map[string]string{"rc.ayaka.io/canary": "true"},
		})
		assert.Equal(t, modeBlock, d.ToValue())
		assert.Equal(t, "opt-in-annotation", d.MatchedRule())
		assert.GreaterOrEqual(t, d.Bucket(), 0)
		assert.Less(t, d.Bucket(), 100)
	})

	t.Run("FallbackDefault", func(t *testing.T) {
		t.Parallel()

		d := spec.Evaluate(string(RolloutFlagHomeVolumeMode), EvalContext{Namespace: testNSProd, Name: "ws-4"})
		assert.Equal(t, modeFS, d.ToValue())
		assert.True(t, d.IsDefault())
	})
}

func TestRolloutValidationRejectsInvalidConfigs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		yaml string
	}{
		{
			name: "PercentageOutOfBounds",
			yaml: "rollouts:\n  homeVolumeMode:\n    default: Filesystem\n    rules:\n      - name: bad\n        percentage: 101\n        value: Block\n",
		},
		{
			name: "EmptyRuleName",
			yaml: "rollouts:\n  homeVolumeMode:\n    default: Filesystem\n    rules:\n      - name: \"\"\n        value: Block\n",
		},
		{
			name: "duplicate rollout rule identity",
			yaml: `rollouts:
  runnerImage:
    rules:
      - name: same
        value: example/one
      - name: same
        value: example/two`,
		},
		{
			name: "duplicate default rule identity",
			yaml: `defaults:
  rules:
    - name: same
      workspace:
        image: example/one
    - name: same
      workspace:
        image: example/two`,
		},
		{
			name: "InvalidVolumeMode",
			yaml: "rollouts:\n  homeVolumeMode:\n    default: InvalidMode\n",
		},
		{
			name: "InvalidGlobPattern",
			yaml: "rollouts:\n  homeVolumeMode:\n    default: Filesystem\n    rules:\n      - name: bad-glob\n        matchNamespaces: [\"[unclosed\"]\n        value: Block\n",
		},
		{
			name: "InvalidBucketBy",
			yaml: "rollouts:\n  homeVolumeMode:\n    default: Filesystem\n    rules:\n      - name: bad-bucket\n        bucketBy: invalid-key\n        value: Block\n",
		},
		{
			name: "EmptyRunnerImageValue",
			yaml: "rollouts:\n  runnerImage:\n    rules:\n      - name: empty-image\n        matchNamespaces: [\"canary-*\"]\n        value: \"\"\n",
		},
		{
			name: "RelativeLXCFSDir",
			yaml: "rollouts:\n  lxcfsDir:\n    default: var/lib/lxcfs\n",
		},
		{
			name: "InvalidRuntimeClassGlob",
			yaml: "rollouts:\n  lxcfsDir:\n    default: /var/lib/lxcfs\n    rules:\n      - name: bad-rc\n        matchRuntimeClasses: [\"[unclosed\"]\n        value: \"\"\n",
		},
		{
			name: "InvalidCELSyntax",
			yaml: "rollouts:\n  lxcfsDir:\n    default: /var/lib/lxcfs\n    rules:\n      - name: bad-cel\n        when: 'runtimeClass =='\n        value: \"\"\n",
		},
		{
			name: "InvalidCELUnknownVariable",
			yaml: "rollouts:\n  lxcfsDir:\n    default: /var/lib/lxcfs\n    rules:\n      - name: bad-var\n        when: 'unknownVar == \"x\"'\n        value: \"\"\n",
		},
		{
			name: "InvalidCELNonBoolOutput",
			yaml: "rollouts:\n  lxcfsDir:\n    default: /var/lib/lxcfs\n    rules:\n      - name: bad-type\n        when: 'runtimeClass'\n        value: \"\"\n",
		},
		{
			name: "InvalidDockerStorageVolumeMode",
			yaml: "rollouts:\n  dockerStorageVolumeMode:\n    default: invalid\n",
		},
		{
			name: "NonPositiveArchiveRestoreParallel",
			yaml: "rollouts:\n  archiveRestoreParallel:\n    default: 4\n    rules:\n      - name: bad-parallel\n        matchNamespaces: [\"canary-*\"]\n        value: 0\n",
		},
		{
			name: "NegativeArchiveAfterSuspended",
			yaml: "rollouts:\n  archiveAfterSuspended:\n    default: -1h\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			store, err := NewStore(ManagerConfig{}, nil, "rv-1")
			require.NoError(t, err)

			beforeGen := store.Current().Generation
			_, err = store.ReloadFromYAML([]byte(tc.yaml), "rv-2")
			require.Error(t, err)
			assert.Equal(t, beforeGen, store.Current().Generation, "invalid rollout YAML must keep previous snapshot")
		})
	}
}

func TestResolveForWorkspaceIsolatesCohortHashes(t *testing.T) {
	t.Parallel()

	raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
rollouts:
  runnerImage:
    rules:
      - name: canary-runner
        matchNamespaces: ["canary-*"]
        value: registry.example.com/rc/runner:canary
  features:
    dockerLazy:
      default: false
      rules:
        - name: canary-lazy
          matchNamespaces: ["canary-*"]
          value: true
`)

	store, err := NewStore(ManagerConfig{}, raw, "rv-1")
	require.NoError(t, err)

	baseCfg := store.Current().Config

	canaryCfg, canaryDecisions := baseCfg.ResolveForWorkspace(EvalContext{Namespace: testNSCanary, Name: testWSFirst, UID: "u1"})
	prodCfg, prodDecisions := baseCfg.ResolveForWorkspace(EvalContext{Namespace: testNSProd, Name: "ws-2", UID: "u2"})

	assert.Equal(t, "registry.example.com/rc/runner:canary", canaryCfg.Runtime.RunnerImage)
	require.NotNil(t, canaryCfg.Docker.Lazy)
	assert.True(t, *canaryCfg.Docker.Lazy)
	assert.Equal(t, "canary-runner", canaryDecisions.ActiveDecisions[string(RolloutFlagRunnerImage)])
	assert.Equal(t, "canary-lazy=true", canaryDecisions.ActiveDecisions[FeatureFlagKey(RolloutFeatureDockerLazy)])

	assert.Equal(t, baseCfg.Runtime.RunnerImage, prodCfg.Runtime.RunnerImage)
	assert.Equal(t, baseCfg.RuntimeConfigHash(), prodCfg.RuntimeConfigHash(), "unmatched cohort keeps base runtimeConfigHash")
	assert.NotEqual(t, prodCfg.RuntimeConfigHash(), canaryCfg.RuntimeConfigHash(), "matched cohort gets distinct runtimeConfigHash")
	assert.Empty(t, prodDecisions.ActiveDecisions)
}

func TestRolloutMatchRuntimeClassesAndLXCFSDir(t *testing.T) {
	t.Parallel()

	raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  lxcfsDir: /var/lib/lxcfs
rollouts:
  lxcfsDir:
    default: /var/lib/lxcfs
    rules:
      - name: skip-kata
        matchRuntimeClasses: ["kata-*"]
        value: ""
`)

	store, err := NewStore(ManagerConfig{}, raw, "rv-1")
	require.NoError(t, err)

	baseCfg := store.Current().Config

	kataCfg, kataDecisions := baseCfg.ResolveForWorkspace(EvalContext{
		Namespace:    testNSTenant,
		Name:         "ws-kata",
		UID:          "u-kata",
		RuntimeClass: testRuntimeClassKata,
	})
	gvisorCfg, gvisorDecisions := baseCfg.ResolveForWorkspace(EvalContext{
		Namespace:    testNSTenant,
		Name:         "ws-gvisor",
		UID:          "u-gvisor",
		RuntimeClass: testRuntimeClassGVisor,
	})

	assert.Empty(t, kataCfg.Runtime.LXCFSDir, "matching kata-* rule must explicitly disable lxcfsDir")
	assert.Equal(t, "skip-kata=disabled", kataDecisions.ActiveDecisions[string(RolloutFlagLXCFSDir)])
	assert.Equal(t, "/var/lib/lxcfs", gvisorCfg.Runtime.LXCFSDir, "non-matching RuntimeClass keeps default lxcfsDir")
	assert.Empty(t, gvisorDecisions.ActiveDecisions)
}

func TestRolloutCELWhenExpression(t *testing.T) {
	t.Parallel()

	raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  lxcfsDir: /var/lib/lxcfs
rollouts:
  lxcfsDir:
    default: /var/lib/lxcfs
    rules:
      - name: skip-vm-or-optout
        when: 'runtimeClass.startsWith("kata-") || ("rc.ayaka.io/disable-lxcfs" in labels && labels["rc.ayaka.io/disable-lxcfs"] == "true")'
        value: ""
  homeVolumeMode:
    default: Filesystem
    rules:
      - name: canary-and-cel
        matchNamespaces: ["tenant-*"]
        when: 'workspace.namespace.startsWith("tenant-") && "tier" in labels && labels["tier"] == "fast" && !("legacy" in annotations)'
        value: Block
`)

	store, err := NewStore(ManagerConfig{}, raw, "rv-1")
	require.NoError(t, err)

	cfg := store.Current().Config

	const (
		testTierFast = "fast"
		testBoolTrue = "true"
	)

	t.Run("MatchesRuntimeClassPrefix", func(t *testing.T) {
		t.Parallel()

		eff, dec := cfg.ResolveForWorkspace(EvalContext{
			Namespace:    testNSTenant,
			Name:         "ws-cel-1",
			RuntimeClass: testRuntimeClassKata,
		})
		assert.Empty(t, eff.Runtime.LXCFSDir)
		assert.Equal(t, "skip-vm-or-optout=disabled", dec.ActiveDecisions[string(RolloutFlagLXCFSDir)])
	})

	t.Run("MatchesOptOutLabelWithNilAnnotations", func(t *testing.T) {
		t.Parallel()

		eff, dec := cfg.ResolveForWorkspace(EvalContext{
			Namespace:    testNSTenant,
			Name:         "ws-cel-2",
			RuntimeClass: testRuntimeClassGVisor,
			Labels:       map[string]string{"rc.ayaka.io/disable-lxcfs": testBoolTrue},
		})
		assert.Empty(t, eff.Runtime.LXCFSDir)
		assert.Equal(t, "skip-vm-or-optout=disabled", dec.ActiveDecisions[string(RolloutFlagLXCFSDir)])
	})

	t.Run("CombinesStructuredMatchersAndCEL", func(t *testing.T) {
		t.Parallel()

		_, fastDec := cfg.ResolveForWorkspace(EvalContext{
			Namespace: testNSTenant,
			Name:      "ws-fast",
			Labels:    map[string]string{"tier": testTierFast},
		})
		assert.Equal(t, "Block", fastDec.HomeVolumeMode.ToValue())
		assert.Equal(t, "canary-and-cel", fastDec.HomeVolumeMode.MatchedRule())

		_, legacyDec := cfg.ResolveForWorkspace(EvalContext{
			Namespace:   testNSTenant,
			Name:        "ws-legacy",
			Labels:      map[string]string{"tier": testTierFast},
			Annotations: map[string]string{"legacy": testBoolTrue},
		})
		assert.Equal(t, "Filesystem", legacyDec.HomeVolumeMode.ToValue())
		assert.True(t, legacyDec.HomeVolumeMode.IsDefault())
	})
}

func TestRolloutDockerAndArchiveFlags(t *testing.T) {
	t.Parallel()

	raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
rollouts:
  dockerDinDImage:
    rules:
      - name: dind-next
        matchNamespaces: ["canary-*"]
        value: docker:29-dind
  dockerStorageVolumeMode:
    default: filesystem
    rules:
      - name: docker-block
        matchNamespaces: ["canary-*"]
        value: block
  archiveKopiaImage:
    rules:
      - name: kopia-next
        matchNamespaces: ["canary-*"]
        value: registry.example.com/kopia:next
  archiveRestoreParallel:
    default: 4
    rules:
      - name: fast-restore
        matchNamespaces: ["canary-*"]
        value: 12
  archiveAfterSuspended:
    default: 24h
    rules:
      - name: quick-archive
        matchNamespaces: ["canary-*"]
        value: 2h
`)

	store, err := NewStore(ManagerConfig{}, raw, "rv-1")
	require.NoError(t, err)

	cfg := store.Current().Config

	canaryCfg, canaryDec := cfg.ResolveForWorkspace(EvalContext{Namespace: testNSCanary, Name: "ws-canary"})
	prodCfg, prodDec := cfg.ResolveForWorkspace(EvalContext{Namespace: testNSProd, Name: "ws-prod"})

	assert.Equal(t, "docker:29-dind", canaryCfg.Docker.DinDImage)
	assert.Equal(t, DockerStorageVolumeModeBlock, canaryCfg.Docker.StorageVolumeMode)
	assert.Equal(t, "registry.example.com/kopia:next", canaryCfg.StorageArchive.KopiaImage)
	require.NotNil(t, canaryCfg.StorageArchive.RestoreParallel)
	assert.Equal(t, 12, *canaryCfg.StorageArchive.RestoreParallel)
	require.NotNil(t, canaryCfg.StorageArchive.AfterSuspended)
	assert.Equal(t, 2*time.Hour, canaryCfg.StorageArchive.AfterSuspended.Duration)
	assert.Equal(t, "dind-next", canaryDec.ActiveDecisions[string(RolloutFlagDockerDinDImage)])
	assert.Equal(t, "docker-block=block", canaryDec.ActiveDecisions[string(RolloutFlagDockerStorageVolumeMode)])
	assert.Equal(t, "kopia-next", canaryDec.ActiveDecisions[string(RolloutFlagArchiveKopiaImage)])
	assert.Equal(t, "fast-restore=12", canaryDec.ActiveDecisions[string(RolloutFlagArchiveRestoreParallel)])
	assert.Equal(t, "quick-archive=2h0m0s", canaryDec.ActiveDecisions[string(RolloutFlagArchiveAfterSuspended)])

	assert.Equal(t, DefaultDockerDinDImage, prodCfg.Docker.DinDImage)
	assert.Equal(t, DockerStorageVolumeModeFilesystem, prodCfg.Docker.StorageVolumeMode)
	require.NotNil(t, prodCfg.StorageArchive.RestoreParallel)
	assert.Equal(t, 4, *prodCfg.StorageArchive.RestoreParallel)
	require.NotNil(t, prodCfg.StorageArchive.AfterSuspended)
	assert.Equal(t, 24*time.Hour, prodCfg.StorageArchive.AfterSuspended.Duration)
	assert.Empty(t, prodDec.ActiveDecisions)
}

func TestKopiaImageRollout(t *testing.T) {
	t.Parallel()

	cfg := ManagerConfig{
		StorageArchive: StorageArchiveConfig{
			KopiaImage: "example/legacy",
			Kopia:      &KopiaConfig{Image: "example/nested"},
		},
	}
	cfg.Rollouts.ArchiveKopiaImage = &RolloutSpec[string]{Default: new("")}
	inherited, before := cfg.ResolveForWorkspace(EvalContext{})
	check := assert.New(t)
	check.Equal(cfval.Default("example/nested"), before.ArchiveKopiaImage)
	check.Equal(cfg.StorageArchive, inherited.StorageArchive)

	cfg.Rollouts.ArchiveKopiaImage.Default = new("example/rollout")
	effective, after := cfg.ResolveForWorkspace(EvalContext{})
	check.Equal(cfval.SourceRollout, after.ArchiveKopiaImage.Source())
	check.Equal("example/rollout", effective.StorageArchive.KopiaImage)
	check.Equal("example/rollout", effective.StorageArchive.Kopia.Image)
	check.Equal("example/nested", cfg.StorageArchive.Kopia.Image)
}

func TestRolloutConfigPatternsMatrix(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	// The old rollout helpers materialized absent optional inputs as false
	// and zero duration even when no rule assigned them. Preserve omission
	// so an unmatched rollout cannot change the effective configuration.
	t.Run("unmatched rollouts leave omitted inputs unset", func(t *testing.T) {
		t.Parallel()

		cfg := ManagerConfig{}
		cfg.Rollouts.Features = map[string]RolloutSpec[bool]{
			"dockerLazy": {},
		}
		cfg.Rollouts.ArchiveAfterSuspended = new(RolloutSpec[metav1.Duration])
		effective, decisions := cfg.ResolveForWorkspace(EvalContext{})
		assert.Nil(t, effective.Docker.Lazy)
		assert.Nil(t, effective.StorageArchive.AfterSuspended)
		assert.False(t, decisions.DockerLazy.IsSet())
		assert.False(t, decisions.ArchiveAfterSuspended.IsSet())
		assert.Len(t, decisions.Evaluations, 2)
	})

	t.Run("OmittedDefaultFallsBackToBaseSection", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  lxcfsDir: /var/lib/lxcfs
docker:
  lazy: true
storageArchive:
  afterSuspended: 24h
  restoreParallel: 8
rollouts:
  lxcfsDir:
    rules:
      - name: skip-kata
        matchRuntimeClasses: ["kata-*"]
        value: ""
  archiveAfterSuspended:
    rules:
      - name: dev-quick
        matchNamespaces: ["dev-*"]
        value: 1h
  archiveRestoreParallel:
    rules:
      - name: dev-parallel
        matchNamespaces: ["dev-*"]
        value: 16
  features:
    dockerLazy:
      rules:
        - name: dev-eager
          matchNamespaces: ["dev-*"]
          value: false
`)

		store, err := NewStore(ManagerConfig{}, raw, "rv-1")
		require.NoError(t, err)

		prodCfg, inherited := store.Current().Config.ResolveForWorkspace(EvalContext{
			Namespace:    testNSProd,
			Name:         "ws-prod",
			RuntimeClass: testRuntimeClassGVisor,
		})
		assert.Equal(t, cfval.SourceDefault, inherited.LXCFSDir.Source())
		assert.Equal(t, "/var/lib/lxcfs", prodCfg.Runtime.LXCFSDir, "omitted rollout default must keep runtime.lxcfsDir")
		require.NotNil(t, prodCfg.Docker.Lazy)
		assert.True(t, *prodCfg.Docker.Lazy, "omitted rollout default must keep docker.lazy")
		require.NotNil(t, prodCfg.StorageArchive.AfterSuspended)
		assert.Equal(t, 24*time.Hour, prodCfg.StorageArchive.AfterSuspended.Duration, "omitted rollout default must keep storageArchive.afterSuspended")
		require.NotNil(t, prodCfg.StorageArchive.RestoreParallel)
		assert.Equal(t, 8, *prodCfg.StorageArchive.RestoreParallel, "omitted rollout default must keep storageArchive.restoreParallel")
	})

	t.Run("ExplicitZeroDefaultOverridesBaseSection", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  lxcfsDir: /var/lib/lxcfs
docker:
  lazy: true
storageArchive:
  afterSuspended: 24h
rollouts:
  lxcfsDir:
    default: ""
    rules:
      - name: gvisor-only
        matchRuntimeClasses: ["gvisor"]
        value: /var/lib/lxcfs
  archiveAfterSuspended:
    default: 0s
  features:
    dockerLazy:
      default: false
`)

		store, err := NewStore(ManagerConfig{}, raw, "rv-1")
		require.NoError(t, err)

		kataCfg, explicit := store.Current().Config.ResolveForWorkspace(EvalContext{
			Namespace:    testNSProd,
			Name:         "ws-kata",
			RuntimeClass: testRuntimeClassKata,
		})
		assert.Equal(t, []cfval.Source{cfval.SourceDefault, cfval.SourceRollout}, explicit.LXCFSDir.Sources())
		assert.Empty(t, kataCfg.Runtime.LXCFSDir, "explicit default \"\" disables lxcfsDir")
		require.NotNil(t, kataCfg.Docker.Lazy)
		assert.False(t, *kataCfg.Docker.Lazy, "explicit default false overrides docker.lazy")
		require.NotNil(t, kataCfg.StorageArchive.AfterSuspended)
		assert.Equal(t, time.Duration(0), kataCfg.StorageArchive.AfterSuspended.Duration, "explicit default 0s overrides storageArchive.afterSuspended")

		gvisorCfg, _ := store.Current().Config.ResolveForWorkspace(EvalContext{
			Namespace:    testNSProd,
			Name:         "ws-gvisor",
			RuntimeClass: testRuntimeClassGVisor,
		})
		assert.Equal(t, "/var/lib/lxcfs", gvisorCfg.Runtime.LXCFSDir)
	})

	t.Run("RuleFallthroughAndMissingBucketLabelDistribution", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
rollouts:
  homeVolumeMode:
    default: Filesystem
    rules:
      - name: disabled-first-rule
        matchNamespaces: ["tenant-*"]
        percentage: 0
        value: Block
      - name: fifty-percent-by-missing-label
        matchNamespaces: ["tenant-*"]
        percentage: 50
        bucketBy: label:missing-tenant-key
        value: Block
`)

		store, err := NewStore(ManagerConfig{}, raw, "rv-1")
		require.NoError(t, err)

		enrolled := 0

		for i := range 200 {
			uid := fmt.Sprintf("uid-%03d", i)

			_, dec := store.Current().Config.ResolveForWorkspace(EvalContext{
				Namespace: testNSTenant,
				Name:      uid,
				UID:       uid,
			})
			if dec.HomeVolumeMode.ToValue() == string(corev1.PersistentVolumeBlock) {
				enrolled++
			}
		}

		assert.Greater(t, enrolled, 60, "missing bucketBy label must fall back to UID and distribute rather than clumping to 0%%")
		assert.Less(t, enrolled, 140, "missing bucketBy label must fall back to UID and distribute rather than clumping to 100%%")
	})

	t.Run("ArchiveOnlyRolloutDoesNotChangeRuntimeConfigHash", func(t *testing.T) {
		t.Parallel()

		store, err := NewStore(ManagerConfig{}, nil, "rv-1")
		require.NoError(t, err)

		beforeHash := store.Current().Config.RuntimeConfigHash()

		_, err = store.ReloadFromYAML([]byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
rollouts:
  archiveAfterSuspended:
    rules:
      - name: quick
        matchNamespaces: ["canary-*"]
        value: 1h
  archiveRestoreParallel:
    rules:
      - name: fast
        matchNamespaces: ["canary-*"]
        value: 16
`), "rv-2")
		require.NoError(t, err)

		canaryCfg, _ := store.Current().Config.ResolveForWorkspace(EvalContext{Namespace: testNSCanary, Name: testWSFirst})
		assert.Equal(t, beforeHash, canaryCfg.RuntimeConfigHash(), "archive-only rollouts must not mark running Pods Outdated")

		// Removing rollouts cleanly reverts to defaults.
		_, err = store.ReloadFromYAML([]byte("apiVersion: config.rc.ayaka.io/v1alpha1\n"), "rv-3")
		require.NoError(t, err)

		revertedCfg, revertedDec := store.Current().Config.ResolveForWorkspace(EvalContext{Namespace: testNSCanary, Name: testWSFirst})
		assert.Nil(t, revertedCfg.StorageArchive.RestoreParallel)
		assert.Empty(t, revertedDec.ActiveDecisions)
	})

	t.Run("HomeVolumeModeRolloutDoesNotMutateEffectiveOrRuntimeConfigHash", func(t *testing.T) {
		t.Parallel()

		const (
			modeBlock = string(corev1.PersistentVolumeBlock)
			modeFS    = string(corev1.PersistentVolumeFilesystem)
		)

		t.Run("preserves existing storage default and hash across cohort rollout", func(t *testing.T) {
			t.Parallel()

			baseYAML := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
defaults:
  workspace:
    storage:
      volumeMode: Filesystem
`)
			store, err := NewStore(ManagerConfig{}, baseYAML, "rv-1")
			require.NoError(t, err)

			canaryCtx := EvalContext{Namespace: testNSCanary, Name: testWSFirst, UID: "u-canary"}
			prodCtx := EvalContext{Namespace: testNSProd, Name: "ws-prod-mode", UID: "u-prod"}

			beforeCanaryCfg, beforeCanaryDec := store.Current().Config.ResolveForWorkspace(canaryCtx)
			beforeHash := beforeCanaryCfg.RuntimeConfigHash()

			assert.Equal(t, modeFS, beforeCanaryDec.HomeVolumeMode.ToValue())

			_, err = store.ReloadFromYAML([]byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
defaults:
  workspace:
    storage:
      volumeMode: Filesystem
rollouts:
  homeVolumeMode:
    default: Filesystem
    rules:
      - name: canary-block
        matchNamespaces: ["canary-*"]
        value: Block
`), "rv-2")
			require.NoError(t, err)

			canaryCfg, canaryDec := store.Current().Config.ResolveForWorkspace(canaryCtx)
			prodCfg, prodDec := store.Current().Config.ResolveForWorkspace(prodCtx)

			assert.Equal(t, modeBlock, canaryDec.HomeVolumeMode.ToValue())
			assert.Equal(t, cfval.SourceRollout, canaryDec.HomeVolumeMode.Source())
			assert.Equal(t, "canary-block=Block", canaryDec.ActiveDecisions[string(RolloutFlagHomeVolumeMode)])
			require.NotNil(t, canaryCfg.Defaults.Workspace.Storage)
			assert.Equal(t, modeFS, canaryCfg.Defaults.Workspace.Storage.VolumeMode, "rollout must not overwrite effective defaults.workspace.storage.volumeMode")
			assert.Equal(t, beforeHash, canaryCfg.RuntimeConfigHash(), "homeVolumeMode rollout must not change RuntimeConfigHash")
			assert.Equal(t, prodCfg.RuntimeConfigHash(), canaryCfg.RuntimeConfigHash(), "matched and unmatched cohorts must share RuntimeConfigHash for homeVolumeMode-only rollouts")
			assert.Equal(t, modeFS, prodDec.HomeVolumeMode.ToValue())
			assert.Empty(t, prodDec.ActiveDecisions)
		})

		t.Run("keeps nil storage defaults and hash when rolling out default mode", func(t *testing.T) {
			t.Parallel()

			store, err := NewStore(ManagerConfig{}, nil, "rv-1")
			require.NoError(t, err)

			ctx := EvalContext{Namespace: testNSCanary, Name: testWSFirst, UID: "u-canary"}
			beforeCfg, _ := store.Current().Config.ResolveForWorkspace(ctx)
			beforeHash := beforeCfg.RuntimeConfigHash()

			_, err = store.ReloadFromYAML([]byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
rollouts:
  homeVolumeMode:
    default: Block
`), "rv-2")
			require.NoError(t, err)

			afterCfg, afterDec := store.Current().Config.ResolveForWorkspace(ctx)
			assert.Equal(t, modeBlock, afterDec.HomeVolumeMode.ToValue())
			assert.Equal(t, cfval.SourceRollout, afterDec.HomeVolumeMode.Source())
			assert.Nil(t, afterCfg.Defaults.Workspace.Storage, "rollout must not synthesize effective defaults.workspace.storage")
			assert.Equal(t, beforeHash, afterCfg.RuntimeConfigHash(), "homeVolumeMode default flip must not change RuntimeConfigHash")
		})
	})

	t.Run("CELMatchesRegexInListAndMissingKeySafety", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
rollouts:
  lxcfsDir:
    default: /var/lib/lxcfs
    rules:
      - name: regex-or-list
        when: 'workspace.runtimeClass.matches("^kata-.*") || workspace.namespace in ["canary-1", "dev-1"]'
        value: ""
      - name: missing-key-safe
        when: 'labels["nonexistent"] == "yes"'
        value: ""
`)

		store, err := NewStore(ManagerConfig{}, raw, "rv-1")
		require.NoError(t, err)

		c1, _ := store.Current().Config.ResolveForWorkspace(EvalContext{Namespace: testNSProd, RuntimeClass: testRuntimeClassKata})
		assert.Empty(t, c1.Runtime.LXCFSDir)

		c2, _ := store.Current().Config.ResolveForWorkspace(EvalContext{Namespace: "dev-1", RuntimeClass: testRuntimeClassGVisor})
		assert.Empty(t, c2.Runtime.LXCFSDir)

		c3, _ := store.Current().Config.ResolveForWorkspace(EvalContext{Namespace: testNSProd, RuntimeClass: testRuntimeClassGVisor})
		assert.Equal(t, "/var/lib/lxcfs", c3.Runtime.LXCFSDir)
	})
}

//nolint:paralleltest // uses goleak.VerifyNone which requires exclusive process goroutine visibility
func TestLiveConfigMapHotReloadIsolatedCache(t *testing.T) {
	kubeconfigPath := os.Getenv("RC_LIVE_KUBECONFIG")
	if kubeconfigPath == "" {
		t.Skip("set RC_LIVE_KUBECONFIG to run live ConfigMap hot-reload integration test")
	}

	defer goleak.VerifyNone(
		t,
		goleak.IgnoreAnyFunction("net/http/internal/http2.(*ClientConn).readLoop"),
	)

	restCfg, err := clientcmd.BuildConfigFromFlags("", kubeconfigPath)
	require.NoError(t, err)

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))

	directClient, err := client.New(restCfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	testNS := fmt.Sprintf("rc-cfg-it-%d", time.Now().UnixNano()%1_000_000)
	cmName := "rc-manager-config"

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	ns := &corev1.Namespace{Name: testNS}
	require.NoError(t, directClient.Create(ctx, ns))

	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()

		_ = directClient.Delete(cleanupCtx, ns)
	}()

	cm := &corev1.ConfigMap{
		Name:      cmName,
		Namespace: testNS,
		Data: map[string]string{
			DefaultConfigMapKey: "apiVersion: config.rc.ayaka.io/v1alpha1\nruntime:\n  runnerImage: registry.example.com/rc/runner:v1\n",
		},
	}
	require.NoError(t, directClient.Create(ctx, cm))

	store, err := NewStore(ManagerConfig{}, ExtractConfigYAML(cm, DefaultConfigMapKey), cm.ResourceVersion)
	require.NoError(t, err)

	mgr, err := ctrl.NewManager(restCfg, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                server.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
	})
	require.NoError(t, err)

	recorder := events.NewFakeRecorder(16)
	rec := &ConfigMapReconciler{
		Namespace: testNS,
		Name:      cmName,
		Key:       DefaultConfigMapKey,
		Store:     store,
		Recorder:  recorder,
	}
	require.NoError(t, rec.SetupWithManager(mgr))

	mgrCtx, mgrCancel := context.WithCancel(ctx)
	mgrDone := make(chan error, 1)

	go func() {
		mgrDone <- mgr.Start(mgrCtx)
	}()

	require.True(t, mgr.GetCache().WaitForCacheSync(ctx))

	// Valid hot reload updates Snapshot in place.
	updated := cm.DeepCopy()
	updated.Data[DefaultConfigMapKey] = "apiVersion: config.rc.ayaka.io/v1alpha1\nruntime:\n  runnerImage: registry.example.com/rc/runner:v2\nrollouts:\n  homeVolumeMode:\n    default: Filesystem\n    rules:\n      - name: canary\n        matchNamespaces: [\"canary-*\"]\n        value: Block\n"
	require.NoError(t, directClient.Update(ctx, updated))

	require.Eventually(t, func() bool {
		return store.Current().Config.Runtime.RunnerImage == "registry.example.com/rc/runner:v2"
	}, 5*time.Second, 20*time.Millisecond)

	genAfterValid := store.Current().Generation

	// Invalid YAML emits ConfigReloadFailed and keeps last-known-good Snapshot.
	bad := updated.DeepCopy()
	bad.Data[DefaultConfigMapKey] = "rollouts:\n  homeVolumeMode:\n    default: NotAValidMode\n"
	require.NoError(t, directClient.Update(ctx, bad))

	require.Eventually(t, func() bool {
		for {
			select {
			case ev := <-recorder.Events:
				if strings.Contains(ev, eventReasonConfigReloadFailed) {
					return true
				}
			default:
				return false
			}
		}
	}, 5*time.Second, 20*time.Millisecond, "reconciler must process and reject invalid YAML")

	assert.Equal(t, genAfterValid, store.Current().Generation)
	assert.Equal(t, "registry.example.com/rc/runner:v2", store.Current().Config.Runtime.RunnerImage)

	mgrCancel()
	require.NoError(t, <-mgrDone)
}

func TestRolloutSources(t *testing.T) {
	t.Parallel()

	spec := RolloutSpec[int]{
		Default: new(1),
		Rules: []RolloutRule[int]{
			{Name: "winner", Value: 0},
			{Name: "other", When: "false", Value: 3},
			{Name: "shadowed", Value: 2},
		},
	}
	field := spec.EvaluateWithFallback("example", 4, EvalContext{}).Map(cfval.ToString)
	check := assert.New(t)
	check.Equal("0", field.ToValue())
	check.Equal("winner", field.MatchedRule())
	trace := field.Attributions()
	require.Len(t, trace, 4)
	check.Equal(cfval.SourceDefault, trace[0].Source)
	check.Equal(cfval.SourceRollout, trace[1].Source)
	check.Empty(trace[1].Rule)
	check.Equal("shadowed", trace[2].Rule)
	check.Equal("winner", trace[3].Rule)
}

func TestRolloutAssignments(t *testing.T) {
	t.Parallel()

	// Exercise each v1alpha1 key through the actual document and target API.
	// The configured fallback must not win over a matching CEL rule.
	const config = `rollouts:
  homeVolumeMode:
    rules: [{name: selected, when: 'name == "probe"', value: Block}]
  runnerImage:
    rules: [{name: selected, when: 'name == "probe"', value: example/linux}]
  rcKubeImage:
    rules: [{name: selected, when: 'name == "probe"', value: example/kube}]
  lxcfsDir:
    rules: [{name: selected, when: 'name == "probe"', value: ""}]
  dockerDinDImage:
    rules: [{name: selected, when: 'name == "probe"', value: example/dind}]
  dockerStorageVolumeMode:
    rules: [{name: selected, when: 'name == "probe"', value: block}]
  archiveKopiaImage:
    rules: [{name: selected, when: 'name == "probe"', value: example/kopia}]
  archiveRestoreParallel:
    rules: [{name: selected, when: 'name == "probe"', value: 3}]
  archiveRestoreMode:
    rules: [{name: selected, when: 'name == "probe"', value: job}]
  archiveFormat:
    rules: [{name: selected, when: 'name == "probe"', value: ext4-block}]
  archiveAfterSuspended:
    default: 1h
    rules: [{name: selected, when: 'name == "probe"', value: 0s}]
  features:
    dockerLazy:
      rules: [{name: selected, when: 'name == "probe"', value: false}]
`

	store, err := NewStore(ManagerConfig{}, []byte(config), "1")
	require.NoError(t, err)

	snapshot := store.Current()
	_, decisions := snapshot.Config.ResolveForWorkspace(EvalContext{Name: "probe"})
	require.Len(t, decisions.Evaluations, 12)

	for _, evaluation := range decisions.Evaluations {
		assert.Equal(t, "selected", evaluation.Rule, evaluation.Flag)
		assert.Equal(t, []Origin{Document}, snapshot.Sources("rollouts."+evaluation.Flag))
	}
}

func TestRolloutText(t *testing.T) {
	t.Parallel()

	store, err := NewStore(ManagerConfig{}, []byte(`
rollouts:
  runnerImage:
    default: ""
  lxcfsDir:
    rules:
      - name: disable
        value: ""
`), "1")
	require.NoError(t, err)

	current := store.Current()
	_, err = store.ReloadFromYAML([]byte(`
rollouts:
  runnerImage:
    rules:
      - name: blank
        value: "   "
`), "2")
	require.ErrorContains(t, err, "rollouts.runnerImage.rules[0].value")
	assert.Same(t, current, store.Current())
}

func TestHasGlob(t *testing.T) {
	t.Parallel()

	for pattern, want := range map[string]bool{
		"ns-a":    false,
		"ns-*":    true,
		"ns-?":    true,
		"ns-[ab]": true,
		`ns\-a`:   true,
		"":        false,
	} {
		assert.Equal(t, want, HasGlob(pattern), pattern)
	}
}
