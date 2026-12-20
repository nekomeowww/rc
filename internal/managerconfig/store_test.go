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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	sdkmetricdata "go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.uber.org/goleak"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestDecodeYAMLRejectsUnknownFields(t *testing.T) {
	t.Parallel()

	_, err := DecodeYAML([]byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  runnerImage: registry.example.com/rc/runner:1.0.0
  unknownTypoField: oops
`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknownTypoField")

	_, err = DecodeYAML([]byte(`
storageArchive:
  staticSecretAccessKey: must-not-be-allowed-in-configmap
`))
	require.Error(t, err, "secret credentials must be rejected by UnmarshalStrict")
}

func TestStorePrecedenceDefaultsConfigMapExplicit(t *testing.T) {
	t.Parallel()

	explicit := ManagerConfig{
		Runtime: RuntimeConfig{
			RCKubeImage: "registry.example.com/rc/rc-kube:from-flag",
		},
	}

	cmYAML := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  runnerImage: registry.example.com/rc/runner:from-cm
  rcKubeImage: registry.example.com/rc/rc-kube:from-cm
lifecycle:
  workspaceStartTimeout: 2h
docker:
  runtimeClass: kata-runtime
  storageVolumeMode: block
  tolerations:
    - key: example.com/kvm
      operator: Equal
      value: "true"
      effect: NoSchedule
storageArchive:
  afterSuspended: 24h
  restoreParallel: 4
`)

	store, err := NewStore(explicit, cmYAML, "rv-1")
	require.NoError(t, err)

	snap := store.Current()
	require.NotNil(t, snap)
	assert.Equal(t, uint64(1), snap.Generation)
	assert.Equal(t, "rv-1", snap.ResourceVersion)
	assert.Equal(t, "registry.example.com/rc/runner:from-cm", snap.Config.Runtime.RunnerImage, "ConfigMap overrides default")
	assert.Equal(t, "registry.example.com/rc/rc-kube:from-flag", snap.Config.Runtime.RCKubeImage, "explicit CLI flag overrides ConfigMap")
	assert.Equal(t, 2*time.Hour, snap.Config.Lifecycle.WorkspaceStartTimeout.Duration)
	assert.Equal(t, 24*time.Hour, snap.Config.StorageArchive.AfterSuspended.Duration)
	assert.Equal(t, 4, *snap.Config.StorageArchive.RestoreParallel)
	require.Len(t, snap.Config.Docker.Tolerations, 1)
	assert.Equal(t, "example.com/kvm", snap.Config.Docker.Tolerations[0].Key)
}

func TestStoreValidateErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		yaml string
		want string
	}{
		{
			name: "UnsupportedAPIVersion",
			yaml: `apiVersion: config.rc.ayaka.io/v99`,
			want: "apiVersion",
		},
		{
			name: "NonPositiveStartTimeout",
			yaml: "lifecycle:\n  workspaceStartTimeout: 0s\n",
			want: "workspaceStartTimeout",
		},
		{
			name: "InvalidDockerVolumeMode",
			yaml: "docker:\n  storageVolumeMode: raw\n",
			want: "storageVolumeMode",
		},
		{
			name: "InvalidCIDR",
			yaml: "needy:\n  gatewayBlockCIDRs:\n    - not-a-cidr\n",
			want: "gatewayBlockCIDRs",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			_, err := NewStore(ManagerConfig{}, []byte(tc.yaml), "rv-bad")
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestStoreHotReloadKeepLastKnownGoodAndConcurrentReads(t *testing.T) {
	t.Parallel()

	store, err := NewStore(ManagerConfig{}, nil, "rv-0")
	require.NoError(t, err)

	var (
		updatesMu sync.Mutex
		updates   []uint64
	)

	store.SetOnUpdate(func(_, next *Snapshot) {
		updatesMu.Lock()

		updates = append(updates, next.Generation)

		updatesMu.Unlock()
	})

	initialHash := store.Current().RuntimeConfigHash

	var (
		wg    sync.WaitGroup
		reads atomic.Int64
	)

	stop := make(chan struct{})

	for range 4 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					snap := store.Current()
					assert.NotNil(t, snap)
					assert.NotEmpty(t, snap.RuntimeConfigHash)
					reads.Add(1)
				}
			}
		})
	}

	require.Eventually(t, func() bool {
		return reads.Load() > 0
	}, time.Second, time.Millisecond, "concurrent readers must observe snapshots before reload")

	snap2, err := store.ReloadFromYAML([]byte("runtime:\n  rcKubeImage: registry.example.com/rc/rc-kube:0.48.0\n"), "rv-2")
	require.NoError(t, err)
	assert.Equal(t, uint64(2), snap2.Generation)
	assert.NotEqual(t, initialHash, snap2.RuntimeConfigHash)

	_, err = store.ReloadFromYAML([]byte("lifecycle:\n  workspaceStartTimeout: -5m\n"), "rv-3")
	require.Error(t, err)
	assert.Equal(t, uint64(2), store.Current().Generation, "invalid reload must keep last known good snapshot")
	assert.Equal(t, "registry.example.com/rc/rc-kube:0.48.0", store.Current().Config.Runtime.RCKubeImage)

	close(stop)
	wg.Wait()

	updatesMu.Lock()
	assert.Equal(t, []uint64{2}, updates)
	updatesMu.Unlock()
}

//nolint:paralleltest // goleak.VerifyNone observes goroutines across the test process.
func TestConfigMapReconcilerHotReloadAndWarningEvent(t *testing.T) {
	defer goleak.VerifyNone(t)

	const testNamespace = "rc-system"

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))

	cm := &corev1.ConfigMap{
		Name:            DefaultConfigMapName,
		Namespace:       testNamespace,
		ResourceVersion: "1",
		Data: map[string]string{
			DefaultConfigMapKey: "lifecycle:\n  workspaceStartTimeout: 2h\n",
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(cm).Build()

	store, err := NewStore(ManagerConfig{}, nil, "")
	require.NoError(t, err)

	recorder := events.NewFakeRecorder(10)

	rec := &ConfigMapReconciler{
		Client:    cl,
		Namespace: testNamespace,
		Name:      DefaultConfigMapName,
		Key:       DefaultConfigMapKey,
		Store:     store,
		Recorder:  recorder,
	}

	req := ctrl.Request{Namespace: testNamespace, Name: DefaultConfigMapName}

	_, err = rec.Reconcile(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, 2*time.Hour, store.Current().Config.Lifecycle.WorkspaceStartTimeout.Duration)

	select {
	case ev := <-recorder.Events:
		assert.Contains(t, ev, eventReasonConfigReloaded)
	case <-time.After(time.Second):
		require.FailNow(t, "expected ConfigReloaded event to be emitted")
	}

	// Push invalid YAML -> must keep 2h and emit Warning event without returning requeue error.
	cm.Data[DefaultConfigMapKey] = "unknownField: boom\n"
	require.NoError(t, cl.Update(t.Context(), cm))

	_, err = rec.Reconcile(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, 2*time.Hour, store.Current().Config.Lifecycle.WorkspaceStartTimeout.Duration)

	select {
	case ev := <-recorder.Events:
		assert.Contains(t, ev, eventReasonConfigReloadFailed)
	case <-time.After(time.Second):
		require.FailNow(t, "expected ConfigReloadFailed warning event to be emitted")
	}

	// Delete ConfigMap -> reverts to built-in default (1h).
	require.NoError(t, cl.Delete(t.Context(), cm))

	_, err = rec.Reconcile(t.Context(), req)
	require.NoError(t, err)
	assert.Equal(t, DefaultWorkspaceStartTimeout, store.Current().Config.Lifecycle.WorkspaceStartTimeout.Duration)
}

func TestStorageArchiveSessionDurationValidation(t *testing.T) {
	t.Parallel()

	t.Run("DefaultIsOneHour", func(t *testing.T) {
		t.Parallel()

		cfg := DefaultConfig()
		require.NotNil(t, cfg.StorageArchive.SessionDuration)
		assert.Equal(t, time.Hour, cfg.StorageArchive.SessionDuration.Duration)
	})

	t.Run("ValidReloadUpdatesSessionDuration", func(t *testing.T) {
		t.Parallel()

		store, err := NewStore(ManagerConfig{}, nil, "")
		require.NoError(t, err)
		assert.Equal(t, time.Hour, store.Current().Config.StorageArchive.SessionDuration.Duration)

		snap, err := store.ReloadFromYAML([]byte("storageArchive:\n  sessionDuration: 2h\n"), "rv-1")
		require.NoError(t, err)
		require.NotNil(t, snap.Config.StorageArchive.SessionDuration)
		assert.Equal(t, 2*time.Hour, snap.Config.StorageArchive.SessionDuration.Duration)
	})

	t.Run("RejectsOutOfRangeOrSubsecondValues", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name string
			yaml string
		}{
			{name: "BelowMinimum", yaml: "storageArchive:\n  sessionDuration: 10m\n"},
			{name: "AboveMaximum", yaml: "storageArchive:\n  sessionDuration: 13h\n"},
			{name: "Subsecond", yaml: "storageArchive:\n  sessionDuration: 15m500ms\n"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				_, err := NewStore(ManagerConfig{}, []byte(tc.yaml), "rv-bad")
				require.Error(t, err)
			})
		}
	})
}

func TestStorageArchiveRestoreModeAndRollout(t *testing.T) {
	t.Parallel()

	t.Run("DefaultIsPod", func(t *testing.T) {
		t.Parallel()

		cfg := DefaultConfig()
		assert.Equal(t, ArchiveRestoreModePod, cfg.StorageArchive.RestoreMode)
	})

	t.Run("ValidReloadUpdatesRestoreMode", func(t *testing.T) {
		t.Parallel()

		store, err := NewStore(ManagerConfig{}, nil, "")
		require.NoError(t, err)
		assert.Equal(t, ArchiveRestoreModePod, store.Current().Config.StorageArchive.RestoreMode)

		snap, err := store.ReloadFromYAML([]byte("storageArchive:\n  restoreMode: job\n"), "rv-1")
		require.NoError(t, err)
		assert.Equal(t, ArchiveRestoreModeJob, snap.Config.StorageArchive.RestoreMode)

		snap, err = store.ReloadFromYAML([]byte("storageArchive:\n  restoreMode: pod\n"), "rv-2")
		require.NoError(t, err)
		assert.Equal(t, ArchiveRestoreModePod, snap.Config.StorageArchive.RestoreMode)
	})

	t.Run("RolloutEvaluatesRuntimeClassAndHotReloads", func(t *testing.T) {
		t.Parallel()

		yamlCfg := `
apiVersion: config.rc.ayaka.io/v1alpha1
storageArchive:
  restoreMode: pod
rollouts:
  archiveRestoreMode:
    rules:
      - name: gvisor-runc-restore
        matchRuntimeClasses: ["gvisor"]
        value: job
      - name: labeled-cel-restore
        when: 'labels["restore-fast"] == "enabled"'
        value: job
`
		store, err := NewStore(ManagerConfig{}, []byte(yamlCfg), "rv-1")
		require.NoError(t, err)

		const restoreNS = "ns-restore"

		cfg := store.Current().Config

		gvisorCfg, gvisorDec := cfg.ResolveForWorkspace(EvalContext{
			Namespace:    restoreNS,
			Name:         "restore-gvisor",
			UID:          "uid-1",
			RuntimeClass: "gvisor",
		})
		assert.Equal(t, ArchiveRestoreModeJob, gvisorCfg.StorageArchive.RestoreMode)
		assert.Equal(t, ArchiveRestoreModeJob, gvisorDec.ArchiveRestoreMode.ToValue())
		assert.Equal(t, "gvisor-runc-restore", gvisorDec.ArchiveRestoreMode.MatchedRule())
		assert.Equal(t, "gvisor-runc-restore=job", gvisorDec.ActiveDecisions[string(RolloutFlagArchiveRestoreMode)])

		celCfg, celDec := cfg.ResolveForWorkspace(EvalContext{
			Namespace: restoreNS,
			Name:      "restore-cel",
			UID:       "uid-2",
			Labels:    map[string]string{"restore-fast": "enabled"},
		})
		assert.Equal(t, ArchiveRestoreModeJob, celCfg.StorageArchive.RestoreMode)
		assert.Equal(t, "labeled-cel-restore=job", celDec.ActiveDecisions[string(RolloutFlagArchiveRestoreMode)])

		kataCfg, kataDec := cfg.ResolveForWorkspace(EvalContext{
			Namespace:    restoreNS,
			Name:         "restore-kata",
			UID:          "uid-3",
			RuntimeClass: "kata-clh",
		})
		assert.Equal(t, ArchiveRestoreModePod, kataCfg.StorageArchive.RestoreMode)
		assert.True(t, kataDec.ArchiveRestoreMode.IsDefault())
		assert.NotContains(t, kataDec.ActiveDecisions, string(RolloutFlagArchiveRestoreMode))
	})

	t.Run("RejectsInvalidRestoreModeValues", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name    string
			yaml    string
			wantErr string
		}{
			{
				name:    "InvalidBaseRestoreMode",
				yaml:    "storageArchive:\n  restoreMode: sidecar\n",
				wantErr: "storageArchive.restoreMode",
			},
			{
				name:    "InvalidRolloutDefault",
				yaml:    "rollouts:\n  archiveRestoreMode:\n    default: invalid\n",
				wantErr: "rollouts.archiveRestoreMode.default",
			},
			{
				name:    "InvalidRolloutRuleValue",
				yaml:    "rollouts:\n  archiveRestoreMode:\n    rules:\n      - name: bad\n        matchRuntimeClasses: [\"gvisor\"]\n        value: invalid\n",
				wantErr: "rollouts.archiveRestoreMode.rules[0].value",
			},
			{
				name:    "EmptyRolloutRuleValue",
				yaml:    "rollouts:\n  archiveRestoreMode:\n    rules:\n      - name: empty\n        matchRuntimeClasses: [\"gvisor\"]\n        value: \"\"\n",
				wantErr: "rollouts.archiveRestoreMode.rules[0].value",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				_, err := NewStore(ManagerConfig{}, []byte(tc.yaml), "rv-bad")
				require.Error(t, err)
				assert.ErrorContains(t, err, tc.wantErr)
			})
		}
	})
}

func TestStorageArchiveFormatAndRollout(t *testing.T) {
	t.Parallel()

	t.Run("DefaultIsKopia", func(t *testing.T) {
		t.Parallel()

		cfg := DefaultConfig()
		assert.Equal(t, ArchiveFormatKopia, cfg.StorageArchive.Format)
	})

	t.Run("ValidReloadUpdatesFormatAndBlockArchiveImage", func(t *testing.T) {
		t.Parallel()

		store, err := NewStore(ManagerConfig{}, nil, "")
		require.NoError(t, err)
		assert.Equal(t, ArchiveFormatKopia, store.Current().Config.StorageArchive.Format)

		snap, err := store.ReloadFromYAML([]byte("storageArchive:\n  format: ext4-block\n  blockArchiveImage: example.com/block-archive:v1\n"), "rv-1")
		require.NoError(t, err)
		assert.Equal(t, ArchiveFormatExt4Block, snap.Config.StorageArchive.Format)
		assert.Equal(t, "example.com/block-archive:v1", snap.Config.StorageArchive.BlockArchiveImage)

		snap, err = store.ReloadFromYAML([]byte("storageArchive:\n  format: kopia\n"), "rv-2")
		require.NoError(t, err)
		assert.Equal(t, ArchiveFormatKopia, snap.Config.StorageArchive.Format)
	})

	t.Run("RolloutEvaluatesRuntimeClassAndCEL", func(t *testing.T) {
		t.Parallel()

		yamlCfg := `
apiVersion: config.rc.ayaka.io/v1alpha1
storageArchive:
  format: kopia
rollouts:
  archiveFormat:
    rules:
      - name: kata-block-archive
        matchRuntimeClasses: ["kata-clh"]
        value: ext4-block
      - name: labeled-block-archive
        when: 'labels["archive-format"] == "ext4-block"'
        value: ext4-block
`
		store, err := NewStore(ManagerConfig{}, []byte(yamlCfg), "rv-1")
		require.NoError(t, err)

		const ns = "ns-archive"

		cfg := store.Current().Config

		kataCfg, kataDec := cfg.ResolveForWorkspace(EvalContext{
			Namespace:    ns,
			Name:         "ws-archive-kata",
			UID:          "uid-kata",
			RuntimeClass: "kata-clh",
		})
		assert.Equal(t, ArchiveFormatExt4Block, kataCfg.StorageArchive.Format)
		assert.Equal(t, ArchiveFormatExt4Block, kataDec.ArchiveFormat.ToValue())
		assert.Equal(t, "kata-block-archive", kataDec.ArchiveFormat.MatchedRule())
		assert.Equal(t, "kata-block-archive=ext4-block", kataDec.ActiveDecisions[string(RolloutFlagArchiveFormat)])

		celCfg, celDec := cfg.ResolveForWorkspace(EvalContext{
			Namespace: ns,
			Name:      "ws-cel",
			UID:       "uid-cel",
			Labels:    map[string]string{"archive-format": "ext4-block"},
		})
		assert.Equal(t, ArchiveFormatExt4Block, celCfg.StorageArchive.Format)
		assert.Equal(t, "labeled-block-archive=ext4-block", celDec.ActiveDecisions[string(RolloutFlagArchiveFormat)])

		defaultCfg, defaultDec := cfg.ResolveForWorkspace(EvalContext{
			Namespace:    ns,
			Name:         "ws-default",
			UID:          "uid-default",
			RuntimeClass: "gvisor",
		})
		assert.Equal(t, ArchiveFormatKopia, defaultCfg.StorageArchive.Format)
		assert.True(t, defaultDec.ArchiveFormat.IsDefault())
		assert.NotContains(t, defaultDec.ActiveDecisions, string(RolloutFlagArchiveFormat))
	})

	t.Run("RejectsInvalidArchiveFormatValues", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name    string
			yaml    string
			wantErr string
		}{
			{
				name:    "InvalidBaseFormat",
				yaml:    "storageArchive:\n  format: tar\n",
				wantErr: "storageArchive.format",
			},
			{
				name:    "InvalidRolloutDefault",
				yaml:    "rollouts:\n  archiveFormat:\n    default: tar\n",
				wantErr: "rollouts.archiveFormat.default",
			},
			{
				name:    "InvalidRolloutRuleValue",
				yaml:    "rollouts:\n  archiveFormat:\n    rules:\n      - name: bad\n        matchRuntimeClasses: [\"kata-clh\"]\n        value: raw\n",
				wantErr: "rollouts.archiveFormat.rules[0].value",
			},
			{
				name:    "EmptyRolloutRuleValue",
				yaml:    "rollouts:\n  archiveFormat:\n    rules:\n      - name: empty\n        matchRuntimeClasses: [\"kata-clh\"]\n        value: \"\"\n",
				wantErr: "rollouts.archiveFormat.rules[0].value",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				_, err := NewStore(ManagerConfig{}, []byte(tc.yaml), "rv-bad")
				require.Error(t, err)
				assert.ErrorContains(t, err, tc.wantErr)
			})
		}
	})
}

func TestStorageArchiveKopiaCacheAndTmpfsReload(t *testing.T) {
	t.Parallel()

	t.Run("ValidHotReloadAndClone", func(t *testing.T) {
		t.Parallel()

		store, err := NewStore(ManagerConfig{}, nil, "")
		require.NoError(t, err)

		yamlCfg := `
apiVersion: config.rc.ayaka.io/v1alpha1
storageArchive:
  kopia:
    image: kopia/kopia:0.22.3
    contentCacheMB: 96
    metadataCacheMB: 256
    tmpfsSize: 2Gi
    extraArgs:
      - --max-list-cache-duration=1m
    extraEnvs:
      - name: KOPIA_LOG_LEVEL
        value: warning
    resources:
      requests:
        cpu: 200m
        memory: 512Mi
      limits:
        cpu: "4"
        memory: 8Gi
`
		snap, err := store.ReloadFromYAML([]byte(yamlCfg), "rv-1")
		require.NoError(t, err)
		require.NotNil(t, snap.Config.StorageArchive.Kopia)
		require.NotNil(t, snap.Config.StorageArchive.Kopia.ContentCacheMB)
		require.NotNil(t, snap.Config.StorageArchive.Kopia.MetadataCacheMB)
		require.NotNil(t, snap.Config.StorageArchive.Kopia.TmpfsSize)
		require.NotNil(t, snap.Config.StorageArchive.Kopia.Resources)
		assert.Equal(t, "kopia/kopia:0.22.3", snap.Config.StorageArchive.Kopia.Image)
		assert.Equal(t, 96, *snap.Config.StorageArchive.Kopia.ContentCacheMB)
		assert.Equal(t, 256, *snap.Config.StorageArchive.Kopia.MetadataCacheMB)
		assert.Equal(t, "2Gi", snap.Config.StorageArchive.Kopia.TmpfsSize.String())
		memLim := snap.Config.StorageArchive.Kopia.Resources.Limits["memory"]
		assert.Equal(t, "8Gi", memLim.String())
		assert.Equal(t, []string{"--max-list-cache-duration=1m"}, snap.Config.StorageArchive.Kopia.ExtraArgs)
		require.Len(t, snap.Config.StorageArchive.Kopia.ExtraEnvs, 1)
		assert.Equal(t, "KOPIA_LOG_LEVEL", snap.Config.StorageArchive.Kopia.ExtraEnvs[0].Name)
		assert.Equal(t, "warning", snap.Config.StorageArchive.Kopia.ExtraEnvs[0].Value)
	})

	t.Run("RejectsNonPositiveValues", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name    string
			yaml    string
			wantErr string
		}{
			{
				name:    "ZeroContentCache",
				yaml:    "storageArchive:\n  kopia:\n    contentCacheMB: 0\n",
				wantErr: "storageArchive.kopia.contentCacheMB",
			},
			{
				name:    "NegativeMetadataCache",
				yaml:    "storageArchive:\n  kopia:\n    metadataCacheMB: -16\n",
				wantErr: "storageArchive.kopia.metadataCacheMB",
			},
			{
				name:    "ZeroTmpfsSize",
				yaml:    "storageArchive:\n  kopia:\n    tmpfsSize: 0\n",
				wantErr: "storageArchive.kopia.tmpfsSize",
			},
			{
				name:    "ZeroMemoryLimit",
				yaml:    "storageArchive:\n  kopia:\n    resources:\n      limits:\n        memory: 0\n",
				wantErr: "storageArchive.kopia.resources.limits[memory]",
			},
			{
				name:    "EmptyExtraArg",
				yaml:    "storageArchive:\n  kopia:\n    extraArgs:\n      - \"\"\n",
				wantErr: "storageArchive.kopia.extraArgs[0]",
			},
			{
				name:    "MissingExtraEnvName",
				yaml:    "storageArchive:\n  kopia:\n    extraEnvs:\n      - value: foo\n",
				wantErr: "storageArchive.kopia.extraEnvs[0].name",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				_, err := NewStore(ManagerConfig{}, []byte(tc.yaml), "rv-bad")
				require.Error(t, err)
				assert.ErrorContains(t, err, tc.wantErr)
			})
		}
	})
}

func TestDefaultsConfigAndRules(t *testing.T) {
	t.Parallel()

	t.Run("rejects defaults.workspace.docker.enabled without runtimeClass or unsafe flag", func(t *testing.T) {
		t.Parallel()

		raw := []byte("defaults:\n  workspace:\n    docker:\n      enabled: true\n")
		_, err := NewStore(ManagerConfig{}, raw, "rv-1")
		require.Error(t, err)
		require.ErrorContains(t, err, "defaults.workspace.docker.enabled")
	})

	t.Run("rejects invalid volumeMode and invalid CEL when expression", func(t *testing.T) {
		t.Parallel()

		_, err := NewStore(ManagerConfig{}, []byte("defaults:\n  env:\n    storage:\n      volumeMode: Raw\n"), "rv-bad-vm")
		require.Error(t, err)
		require.ErrorContains(t, err, "defaults.env.storage.volumeMode")

		_, err = NewStore(ManagerConfig{}, []byte("defaults:\n  rules:\n    - name: bad-cel\n      when: '1 + 2'\n"), "rv-bad-cel")
		require.Error(t, err)
		require.ErrorContains(t, err, "defaults.rules[0].when")
	})

	t.Run("resolves workspace and env defaults with conditional when rules", func(t *testing.T) {
		t.Parallel()

		raw := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
docker:
  runtimeClass: kata-runtime
defaults:
  workspace:
    image: ghcr.io/example/runner:1.0.0
    storage:
      storageClassName: block-sc
      volumeMode: Block
    docker:
      enabled: true
    warmPoolRef:
      name: pool-default
  env:
    storage:
      storageClassName: block-sc
      volumeMode: Block
  rules:
    - name: gpu-no-kata-dind
      when: 'workspace.labels["profile"] == "gpu"'
      workspace:
        docker:
          enabled: false
        warmPoolRef:
          name: pool-gpu
    - name: env-fs-override
      when: 'env.namespace == "legacy-envs"'
      env:
        storage:
          volumeMode: Filesystem
`)
		store, err := NewStore(ManagerConfig{}, raw, "rv-2")
		require.NoError(t, err)

		cfg := store.Current().Config

		const testDevNamespace = "dev"

		// Default Linux Workspace inherits base defaults.
		effDefault, decDefault := cfg.ResolveForWorkspace(EvalContext{
			Namespace: testDevNamespace,
			Name:      "ws-1",
		})
		assert.Equal(t, "ghcr.io/example/runner:1.0.0", effDefault.Runtime.RunnerImage)
		assert.Equal(t, "Block", decDefault.HomeVolumeMode.ToValue())
		require.NotNil(t, decDefault.WorkspaceDefaults.Storage)
		assert.Equal(t, "block-sc", decDefault.WorkspaceDefaults.Storage.StorageClassName)
		require.NotNil(t, decDefault.WorkspaceDefaults.Docker)
		require.NotNil(t, decDefault.WorkspaceDefaults.Docker.Enabled)
		assert.True(t, *decDefault.WorkspaceDefaults.Docker.Enabled)
		require.NotNil(t, decDefault.WorkspaceDefaults.WarmPoolRef)
		assert.Equal(t, "pool-default", decDefault.WorkspaceDefaults.WarmPoolRef.Name)

		// GPU-labeled Workspace matches the when rule, overriding docker.enabled=false and warmPoolRef
		// while preserving storage defaults from defaults.workspace.
		_, decGPU := cfg.ResolveForWorkspace(EvalContext{
			Namespace: testDevNamespace,
			Name:      "ws-gpu",
			Labels:    map[string]string{"profile": "gpu"},
		})
		require.NotNil(t, decGPU.WorkspaceDefaults.Docker)
		require.NotNil(t, decGPU.WorkspaceDefaults.Docker.Enabled)
		assert.False(t, *decGPU.WorkspaceDefaults.Docker.Enabled)
		require.NotNil(t, decGPU.WorkspaceDefaults.WarmPoolRef)
		assert.Equal(t, "pool-gpu", decGPU.WorkspaceDefaults.WarmPoolRef.Name)
		assert.Equal(t, "Block", decGPU.HomeVolumeMode.ToValue())

		// Env defaults + env when rule.
		envDefault, matchedDefault := cfg.Defaults.ResolveEnv(EvalContext{Namespace: testDevNamespace, Name: "e1"})
		assert.Empty(t, matchedDefault)
		require.NotNil(t, envDefault.Storage)
		assert.Equal(t, "block-sc", envDefault.Storage.StorageClassName)
		assert.Equal(t, "Block", envDefault.Storage.VolumeMode)

		envLegacy, matchedLegacy := cfg.Defaults.ResolveEnv(EvalContext{Namespace: "legacy-envs", Name: "e2"})
		assert.Equal(t, []string{"env-fs-override"}, matchedLegacy)
		require.NotNil(t, envLegacy.Storage)
		assert.Equal(t, "block-sc", envLegacy.Storage.StorageClassName)
		assert.Equal(t, "Filesystem", envLegacy.Storage.VolumeMode)

		// Unrelated env/rule edits must not change RuntimeConfigHash for an unaffected Workspace.
		rawUpdated := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
docker:
  runtimeClass: kata-runtime
defaults:
  workspace:
    image: ghcr.io/example/runner:1.0.0
    storage:
      storageClassName: block-sc
      volumeMode: Block
    docker:
      enabled: true
    warmPoolRef:
      name: pool-default
  env:
    storage:
      storageClassName: other-sc
      volumeMode: Filesystem
  rules:
    - name: gpu-no-kata-dind
      when: 'workspace.labels["profile"] == "gpu"'
      workspace:
        docker:
          enabled: false
        warmPoolRef:
          name: pool-gpu
`)
		store2, err := NewStore(ManagerConfig{}, rawUpdated, "rv-3")
		require.NoError(t, err)

		effDefault2, _ := store2.Current().Config.ResolveForWorkspace(EvalContext{
			Namespace: testDevNamespace,
			Name:      "ws-1",
		})
		assert.Equal(t, effDefault.RuntimeConfigHash(), effDefault2.RuntimeConfigHash())
	})
}

// ROOT CAUSE:
// Reloading only the Workspace's needy image could mix incompatible daemon
// and runner versions. Needy changes now require a coordinated restart.
func TestStoreNeedyReload(t *testing.T) {
	t.Parallel()

	initial := []byte("needy:\n  image: registry.example.com/needy:1\n  kvmResource: example.com/kvm\n  kvmGroup: 104\n  controllerNamespace: manager-system\n")
	store, err := NewStore(ManagerConfig{}, initial, "1")
	require.NoError(t, err)

	before := store.Current()
	_, err = store.ReloadFromYAML([]byte("needy:\n  image: registry.example.com/needy:2\n"), "2")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "require a manager restart")
	assert.Same(t, before, store.Current())
	_, err = store.ReloadFromYAML(append(initial, []byte("runtime:\n  rcKubeImage: registry.example.com/rc-kube:2\n")...), "3")
	require.NoError(t, err)
	assert.Equal(t, before.Config.Needy, store.Current().Config.Needy)
	assert.Equal(t, "registry.example.com/rc-kube:2", store.Current().Config.Runtime.RCKubeImage)
}

func TestManagerSources(t *testing.T) {
	t.Parallel()

	flags := ManagerConfig{Runtime: RuntimeConfig{PodLevelResources: new(false)}}
	env := ManagerConfig{StorageArchive: StorageArchiveConfig{DisableTLS: new(false)}}
	store, err := NewStore(flags, []byte(`
runtime:
  runnerImage: example/runner
  podLevelResources: true
storageArchive:
  disableTLS: true
`), "1", WithEnvironment(env))
	require.NoError(t, err)

	first := store.Current()
	check := assert.New(t)
	check.Equal(new(false), first.Config.Runtime.PodLevelResources)
	check.Equal(new(false), first.Config.StorageArchive.DisableTLS)
	check.Equal([]Origin{Builtin, Document}, first.Sources("runtime.runnerImage"))
	check.Equal([]Origin{Document, Explicit}, first.Sources("runtime.podLevelResources"))
	check.Equal([]Origin{Builtin, Document, Environment}, first.Sources("storageArchive.disableTLS"))

	next, err := store.ReloadFromYAML(nil, "2")
	require.NoError(t, err)
	check.Equal([]Origin{Builtin}, next.Sources("runtime.runnerImage"))
	check.Equal([]Origin{Explicit}, next.Sources("runtime.podLevelResources"))
	check.Equal([]Origin{Builtin, Document}, first.Sources("runtime.runnerImage"))
}

func TestManagerConfigCopy(t *testing.T) {
	t.Parallel()

	const labelKey = "example.org/tier"

	in := ManagerConfig{
		Docker: DockerConfig{
			NodeSelector: map[string]string{labelKey: "one"},
			Tolerations:  []corev1.Toleration{},
		},
		StorageArchive: StorageArchiveConfig{
			Kopia: &KopiaConfig{
				ExtraEnvs: []corev1.EnvVar{{ValueFrom: new(corev1.EnvVarSource)}},
				Resources: &corev1.ResourceRequirements{Requests: corev1.ResourceList{}},
			},
		},
		Rollouts: RolloutsConfig{
			RunnerImage: &RolloutSpec[string]{
				Default: new("runner"),
				Rules:   []RolloutRule[string]{},
			},
		},
	}
	out := cloneManagerConfig(in)
	require.Equal(t, in, out)
	check := assert.New(t)
	check.NotSame(in.Rollouts.RunnerImage.Default, out.Rollouts.RunnerImage.Default)
	check.NotSame(in.StorageArchive.Kopia.ExtraEnvs[0].ValueFrom, out.StorageArchive.Kopia.ExtraEnvs[0].ValueFrom)
	out.Docker.NodeSelector[labelKey] = "two"
	check.Equal("one", in.Docker.NodeSelector[labelKey])
	check.NotNil(out.Docker.Tolerations)
	check.Nil(out.Needy.KVMTolerations)
}

func TestStoreResolveForWorkspaceAndWarmPool(t *testing.T) {
	t.Parallel()

	const resolveNamespace = "resolve-ns"

	t.Run("returns error when store or snapshot is nil", func(t *testing.T) {
		t.Parallel()

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-resolve",
			Namespace: resolveNamespace,
		}
		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-resolve",
			Namespace: resolveNamespace,
		}

		var nilStore *Store

		_, err := nilStore.ResolveForWorkspace(t.Context(), ws, nil)
		require.EqualError(t, err, "manager config store is not configured")

		_, err = nilStore.ResolveForWarmPool(t.Context(), pool, nil)
		require.EqualError(t, err, "manager config store is not configured")

		emptyStore := &Store{}

		_, err = emptyStore.ResolveForWorkspace(t.Context(), ws, nil)
		require.EqualError(t, err, "manager config store is not configured")

		_, err = emptyStore.ResolveForWarmPool(t.Context(), pool, nil)
		require.EqualError(t, err, "manager config store is not configured")
	})

	t.Run("resolves workspace and warm pool configs and records rollout metrics", func(t *testing.T) {
		t.Parallel()

		yamlCfg := []byte(`
apiVersion: config.rc.ayaka.io/v1alpha1
runtime:
  runnerImage: registry.example.com/rc/runner:default
rollouts:
  runnerImage:
    rules:
      - name: canary-runner
        when: 'labels["canary"] == "enabled"'
        value: registry.example.com/rc/runner:canary
`)

		store, err := NewStore(ManagerConfig{}, yamlCfg, "rv-1")
		require.NoError(t, err)

		reader := sdkmetric.NewManualReader()
		provider := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		t.Cleanup(func() {
			_ = provider.Shutdown(t.Context())
		})

		metrics, err := NewRolloutMetrics(provider.Meter("test"))
		require.NoError(t, err)

		ws := &workspacesv1alpha1.Workspace{
			Name:      "ws-canary",
			Namespace: resolveNamespace,
			Labels: map[string]string{
				"canary": "enabled",
			},
		}

		wsResolved, err := store.ResolveForWorkspace(t.Context(), ws, metrics)
		require.NoError(t, err)
		require.NotNil(t, wsResolved)
		assert.Equal(t, "registry.example.com/rc/runner:canary", wsResolved.RunnerImage().ToValue())
		assert.Equal(t, "canary-runner", wsResolved.Rollouts.RunnerImage.MatchedRule())

		pool := &workspacesv1alpha1.WorkspaceWarmPool{
			Name:      "pool-default",
			Namespace: resolveNamespace,
		}

		poolResolved, err := store.ResolveForWarmPool(t.Context(), pool, metrics)
		require.NoError(t, err)
		require.NotNil(t, poolResolved)
		assert.Equal(t, "registry.example.com/rc/runner:default", poolResolved.RunnerImage().ToValue())
		assert.True(t, poolResolved.Rollouts.RunnerImage.IsDefault())

		var collected sdkmetricdata.ResourceMetrics
		require.NoError(t, reader.Collect(t.Context(), &collected))

		var total int64

		for _, scope := range collected.ScopeMetrics {
			for _, metricItem := range scope.Metrics {
				if metricItem.Name != "rc.manager.rollout.evaluations" {
					continue
				}

				sum, ok := metricItem.Data.(sdkmetricdata.Sum[int64])
				require.True(t, ok)

				for _, point := range sum.DataPoints {
					total += point.Value
				}
			}
		}

		assert.Equal(t, int64(2), total, "expected one rollout evaluation metric per resolve call")
	})
}
