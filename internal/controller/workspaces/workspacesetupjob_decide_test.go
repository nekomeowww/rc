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

package workspaces

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nekomeowww/rc/envbuild/pkg/report"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
)

const (
	testSetupShellHookPath  = "/opt/rc/setups/py312/activate.sh"
	testSetupBinPath        = "/opt/rc/setups/py312/bin"
	testSetupMountPath      = "/opt/rc/setups/py312"
	testSetupName           = "py312"
	testSetupArch           = "amd64"
	testSetupLibc           = "glibc"
	testBadImageSetupName   = "bad-image"
	testBadSubPathSetupName = "bad-subpath"
	testSetupJobPodName     = "rc-setup-abc-pod"
	testReasonOOMKilled     = "OOMKilled"
	testBuildSecretName     = "npm-secret"
	testPushSecretName      = "push-creds"
	testBuildNamespace      = "ns-a"
	testOOMJobName          = "rc-setup-oom-job"
	testEnvRepository       = "registry.example.com/envs/demo"
	testEnvBuildImage       = "registry.example.com/envbuild:v1"
	testSetupJobName        = "demo-build"
	testSetupJobRenderName  = "rc-setup-abc-123"
	testSetupJobBuildKey    = "abc123456789"
	testRegistryCAName      = "registry-ca"
	testSecretTokenKey      = "token"
	testBaseImage           = "registry.example.com/base:latest"
	testSetupRuntimeClass   = "gvisor"
	testDropAllCapability   = "ALL"
	testPrepareStage        = "prepare"
	testSetupWorkDirArg     = "--work-dir=/var/run/rc/setup"
	testSpecFileArg         = "--spec-file=/var/run/rc/envspec/envspec.json"
	testEnvSpecFileName     = "envspec.json"
	testSetupRepository     = "registry.example.com/setups"
	testOtherSecretKey      = "other"
	testSleepCommand        = "sleep"
)

func TestDeriveSetupJobBatchName(t *testing.T) {
	t.Parallel()

	name1 := DeriveSetupJobBatchName("build-a", types.UID("uid-1"), "deadbeefcafebabe123456")
	name2 := DeriveSetupJobBatchName("build-a", types.UID("uid-1"), "deadbeefcafebabe123456")
	name3 := DeriveSetupJobBatchName("build-a", types.UID("uid-2"), "deadbeefcafebabe123456")

	assert.Equal(t, name1, name2, "same job + buildKey must derive identical batch Job name")
	assert.NotEqual(t, name1, name3, "distinct UIDs must not collide")
	assert.LessOrEqual(t, len(name1), 63)
	assert.Contains(t, name1, "rc-setup-deadbeefcafe-")
}

func TestValidateBuildSecretOptIn(t *testing.T) {
	t.Parallel()

	spec := workspacesv1alpha1.WorkspaceSetupJobSpec{
		EnvSpecJSON: `{"schemaVersion":"envspec/v1"}`,
		Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
			EnvRepository: testEnvRepository,
			PushSecretRef: testPushSecretName,
		},
		BuildSecretRefs: []workspacesv1alpha1.WorkspaceSetupJobSecretRef{
			{
				ID:         "npm_token",
				SecretName: testBuildSecretName,
				Key:        testSecretTokenKey,
			},
		},
	}

	// Missing secret fails closed.
	reason, _ := ValidateBuildSecretOptIn(spec, map[string]*corev1.Secret{})
	assert.Equal(t, ReasonSetupJobSecretNotFound, reason)

	// Push secret without opt-in label fails closed.
	reason, _ = ValidateBuildSecretOptIn(spec, map[string]*corev1.Secret{
		testPushSecretName: {
			ObjectMeta: metav1.ObjectMeta{
				Name: testPushSecretName,
			},
		},
	})
	assert.Equal(t, ReasonSetupJobSecretNotOptedIn, reason)

	// Build secret without opt-in label fails closed.
	reason, _ = ValidateBuildSecretOptIn(spec, map[string]*corev1.Secret{
		testPushSecretName: {
			ObjectMeta: metav1.ObjectMeta{
				Name: testPushSecretName,
				Labels: map[string]string{
					workspacesv1alpha1.BuildSecretOptInLabel: workspacesv1alpha1.BuildSecretOptInValue,
				},
			},
		},
		testBuildSecretName: {
			ObjectMeta: metav1.ObjectMeta{
				Name: testBuildSecretName,
			},
			Data: map[string][]byte{
				testSecretTokenKey: []byte("s3cr3t"),
			},
		},
	})
	assert.Equal(t, ReasonSetupJobSecretNotOptedIn, reason)

	// Missing key in opted-in build secret fails closed.
	reason, _ = ValidateBuildSecretOptIn(spec, map[string]*corev1.Secret{
		testPushSecretName: {
			ObjectMeta: metav1.ObjectMeta{
				Name: testPushSecretName,
				Labels: map[string]string{
					workspacesv1alpha1.BuildSecretOptInLabel: workspacesv1alpha1.BuildSecretOptInValue,
				},
			},
		},
		testBuildSecretName: {
			ObjectMeta: metav1.ObjectMeta{
				Name: testBuildSecretName,
				Labels: map[string]string{
					workspacesv1alpha1.BuildSecretOptInLabel: workspacesv1alpha1.BuildSecretOptInValue,
				},
			},
			Data: map[string][]byte{
				testOtherSecretKey: []byte("x"),
			},
		},
	})
	assert.Equal(t, ReasonSetupJobInvalidSpec, reason)

	// All secrets opted-in with required keys passes.
	reason, msg := ValidateBuildSecretOptIn(spec, map[string]*corev1.Secret{
		testPushSecretName: {
			ObjectMeta: metav1.ObjectMeta{
				Name: testPushSecretName,
				Labels: map[string]string{
					workspacesv1alpha1.BuildSecretOptInLabel: workspacesv1alpha1.BuildSecretOptInValue,
				},
			},
		},
		testBuildSecretName: {
			ObjectMeta: metav1.ObjectMeta{
				Name: testBuildSecretName,
				Labels: map[string]string{
					workspacesv1alpha1.BuildSecretOptInLabel: workspacesv1alpha1.BuildSecretOptInValue,
				},
			},
			Data: map[string][]byte{
				testSecretTokenKey: []byte("s3cr3t"),
			},
		},
	})
	assert.Empty(t, reason)
	assert.Empty(t, msg)
}

func TestAdmitSetupJob(t *testing.T) {
	t.Parallel()

	released := metav1.NewTime(time.Now().UTC().Add(-time.Minute))

	current := &workspacesv1alpha1.WorkspaceSetupJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-3",
			Namespace: testBuildNamespace,
		},
	}

	t.Run("admits a queued job once a slot is released", func(t *testing.T) {
		t.Parallel()

		activeJobs := []workspacesv1alpha1.WorkspaceSetupJob{
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "job-1",
					Namespace: testBuildNamespace,
				},
				Status: workspacesv1alpha1.WorkspaceSetupJobStatus{
					Phase: workspacesv1alpha1.WorkspaceSetupJobPhaseBuilding,
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "job-2",
					Namespace: testBuildNamespace,
				},
				Status: workspacesv1alpha1.WorkspaceSetupJobStatus{
					Phase: workspacesv1alpha1.WorkspaceSetupJobPhaseBuilding,
				},
			},
		}

		admitted, reason, _ := AdmitSetupJob(current, activeJobs, SetupJobConcurrencyConfig{
			MaxPerNamespace: 2,
			MaxClusterWide:  4,
		})
		assert.False(t, admitted)
		assert.Equal(t, ReasonSetupJobQueued, reason)

		// Once job-2 releases its slot, job-3 is admitted.
		activeJobs[1].Status.SlotReleasedAt = &released
		admitted, reason, _ = AdmitSetupJob(current, activeJobs, SetupJobConcurrencyConfig{
			MaxPerNamespace: 2,
			MaxClusterWide:  4,
		})
		assert.True(t, admitted)
		assert.Empty(t, reason)
	})

	t.Run("queues a job when the cluster-wide limit is reached", func(t *testing.T) {
		t.Parallel()

		clusterFull := []workspacesv1alpha1.WorkspaceSetupJob{
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "other-1",
					Namespace: "ns-b",
				},
				Status: workspacesv1alpha1.WorkspaceSetupJobStatus{
					Phase: workspacesv1alpha1.WorkspaceSetupJobPhaseBuilding,
				},
			},
			{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "other-2",
					Namespace: "ns-c",
				},
				Status: workspacesv1alpha1.WorkspaceSetupJobStatus{
					Phase: workspacesv1alpha1.WorkspaceSetupJobPhaseBuilding,
				},
			},
		}
		admitted, reason, _ := AdmitSetupJob(current, clusterFull, SetupJobConcurrencyConfig{
			MaxPerNamespace: 2,
			MaxClusterWide:  2,
		})
		assert.False(t, admitted)
		assert.Equal(t, ReasonSetupJobQueued, reason)
	})
}

func TestShouldReleaseSlot(t *testing.T) {
	t.Parallel()

	now := time.Now().UTC()
	buildingJob := &workspacesv1alpha1.WorkspaceSetupJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-1",
			Namespace: testBuildNamespace,
		},
		Status: workspacesv1alpha1.WorkspaceSetupJobStatus{
			Phase: workspacesv1alpha1.WorkspaceSetupJobPhaseBuilding,
		},
	}
	unschedPod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: testSetupJobPodName,
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodPending,
			Conditions: []corev1.PodCondition{
				{
					Type:               corev1.PodScheduled,
					Status:             corev1.ConditionFalse,
					Reason:             corev1.PodReasonUnschedulable,
					LastTransitionTime: metav1.NewTime(now.Add(-3 * time.Minute)),
				},
			},
		},
	}

	t.Run("releases the slot of a Pod unschedulable past the grace period", func(t *testing.T) {
		t.Parallel()

		assert.True(t, ShouldReleaseSlot(buildingJob, []corev1.Pod{unschedPod}, now, 2*time.Minute))
	})

	t.Run("keeps the slot within the grace period", func(t *testing.T) {
		t.Parallel()

		assert.False(t, ShouldReleaseSlot(buildingJob, []corev1.Pod{unschedPod}, now, 5*time.Minute))
	})
}

func TestDetectJobPodOOM(t *testing.T) {
	t.Parallel()

	oom, src := DetectJobPodOOM(nil)
	assert.False(t, oom)
	assert.Empty(t, src)

	jobOOMPod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: testSetupJobPodName,
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: setupJobContainerName,
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{
							Reason: testReasonOOMKilled,
						},
					},
				},
			},
		},
	}
	oom, src = DetectJobPodOOM([]corev1.Pod{jobOOMPod})
	assert.True(t, oom)
	assert.Equal(t, "job-pod/"+testSetupJobPodName, src)
}

func mustRenderSetupJob(t *testing.T, in RenderSetupJobInput) *batchv1.Job {
	t.Helper()

	if in.Platform == (envspec.PlatformSpec{}) {
		in.Platform = envspec.PlatformSpec{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		}
	}
	if in.BaseImage == "" {
		in.BaseImage = testBaseImage
	}
	rendered, err := RenderSetupJob(in)
	require.NoError(t, err)

	return rendered
}

func findSetupJobVolume(podSpec corev1.PodSpec, name string) *corev1.Volume {
	for i := range podSpec.Volumes {
		if podSpec.Volumes[i].Name == name {
			return &podSpec.Volumes[i]
		}
	}

	return nil
}

func findSetupJobContainer(t *testing.T, containers []corev1.Container, name string) corev1.Container {
	t.Helper()

	for _, c := range containers {
		if c.Name == name {
			return c
		}
	}
	require.Failf(t, "container not found", "container %q", name)

	return corev1.Container{}
}

func setupJobMountNames(c corev1.Container) []string {
	names := make([]string, 0, len(c.VolumeMounts))
	for _, m := range c.VolumeMounts {
		names = append(names, m.Name)
	}

	return names
}

func assertSetupJobNonRootStage(t *testing.T, c corev1.Container) {
	t.Helper()

	assert.Equal(t, testEnvBuildImage, c.Image)
	assert.Equal(t, []string{setupJobEnvBuildExecutable}, c.Command)
	require.NotNil(t, c.SecurityContext)
	require.NotNil(t, c.SecurityContext.RunAsNonRoot)
	assert.True(t, *c.SecurityContext.RunAsNonRoot)
	require.NotNil(t, c.SecurityContext.RunAsUser)
	assert.Equal(t, int64(1000), *c.SecurityContext.RunAsUser)
	require.NotNil(t, c.SecurityContext.ReadOnlyRootFilesystem)
	assert.True(t, *c.SecurityContext.ReadOnlyRootFilesystem)
	require.NotNil(t, c.SecurityContext.AllowPrivilegeEscalation)
	assert.False(t, *c.SecurityContext.AllowPrivilegeEscalation)
	require.NotNil(t, c.SecurityContext.Capabilities)
	assert.Equal(t, []corev1.Capability{testDropAllCapability}, c.SecurityContext.Capabilities.Drop)
	assert.Contains(t, c.Env, corev1.EnvVar{
		Name:  "HOME",
		Value: "/tmp",
	})
	assert.Contains(t, c.Env, corev1.EnvVar{
		Name:  "TMPDIR",
		Value: "/tmp",
	})
	// Which stage may write which work volume is asserted separately.
	assert.Subset(t, setupJobMountNames(c), []string{
		setupJobPreparedVolumeName,
		setupJobTempVolumeName,
		setupJobEnvSpecVolumeName,
		"docker-config",
		"registry-ca",
	})
}

func TestRenderSetupJob(t *testing.T) {
	t.Parallel()

	t.Run("separates the root setup from registry credentials", func(t *testing.T) {
		t.Parallel()

		setupJob := &workspacesv1alpha1.WorkspaceSetupJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:      testSetupJobName,
				Namespace: testTenantA,
			},
			Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
				EnvSpecJSON: testValidEnvSpecJSON,
				NoCache:     true,
				Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
					EnvRepository:    testEnvRepository,
					SetupRepository:  testSetupRepository,
					PushSecretRef:    "reg-push",
					InsecureRegistry: true,
					RegistryCABundleRef: &workspacesv1alpha1.WorkspaceSetupJobConfigMapKeyRef{
						Name: testRegistryCAName,
					},
				},
				BuildSecretRefs: []workspacesv1alpha1.WorkspaceSetupJobSecretRef{
					{
						ID:         "pypi_token",
						SecretName: "pypi-secret",
						Key:        testSecretTokenKey,
					},
				},
			},
		}

		rendered := mustRenderSetupJob(t, RenderSetupJobInput{
			SetupJob:         setupJob,
			JobName:          testSetupJobRenderName,
			BuildKey:         testSetupJobBuildKey,
			EnvBuildImage:    testEnvBuildImage,
			BaseImage:        testBaseImage,
			RuntimeClassName: testSetupRuntimeClass,
		})

		require.NotNil(t, rendered.Spec.BackoffLimit)
		assert.Equal(t, int32(0), *rendered.Spec.BackoffLimit)
		require.NotNil(t, rendered.Spec.ActiveDeadlineSeconds)
		assert.Equal(t, int64(3600), *rendered.Spec.ActiveDeadlineSeconds)
		require.NotNil(t, rendered.Spec.TTLSecondsAfterFinished)
		assert.Equal(t, int32(600), *rendered.Spec.TTLSecondsAfterFinished)

		podSpec := rendered.Spec.Template.Spec
		require.NotNil(t, podSpec.AutomountServiceAccountToken)
		assert.False(t, *podSpec.AutomountServiceAccountToken)
		require.NotNil(t, podSpec.RuntimeClassName)
		assert.Equal(t, testSetupRuntimeClass, *podSpec.RuntimeClassName)
		assert.Equal(t, []corev1.LocalObjectReference{
			{
				Name: "reg-push",
			},
		}, podSpec.ImagePullSecrets)
		assert.Equal(t, &corev1.PodSecurityContext{
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeRuntimeDefault,
			},
		}, podSpec.SecurityContext, "users are set per container because setup-run is root")

		for _, name := range []string{
			setupJobPreparedVolumeName,
			setupJobOutputVolumeName,
		} {
			v := findSetupJobVolume(podSpec, name)
			require.NotNil(t, v, name)
			assert.NotNil(t, v.EmptyDir, name)
		}

		require.Len(t, podSpec.InitContainers, 3)
		assert.Equal(t, []string{
			setupJobEnvBuildInstallContainerName,
			setupJobPrepareContainerName,
			setupJobRunContainerName,
		}, []string{
			podSpec.InitContainers[0].Name,
			podSpec.InitContainers[1].Name,
			podSpec.InitContainers[2].Name,
		})
		assert.Equal(t, testEnvBuildImage, podSpec.InitContainers[0].Image)

		prepare := findSetupJobContainer(t, podSpec.InitContainers, setupJobPrepareContainerName)
		assertSetupJobNonRootStage(t, prepare)
		assert.Equal(t, []string{
			testPrepareStage,
			testSetupWorkDirArg,
			testSpecFileArg,
			"--env-repo=" + testEnvRepository,
			"--setup-repo=" + testSetupRepository,
			"--lock-mode=floating",
			"--cache-scope=namespace/" + testTenantA,
			"--no-cache=true",
			"--insecure-registry=true",
			"--docker-config-dir=/var/run/rc/docker",
			"--registry-ca-file=/var/run/rc/registry-ca/ca.crt",
		}, prepare.Args)

		run := findSetupJobContainer(t, podSpec.InitContainers, setupJobRunContainerName)
		assert.Equal(t, testBaseImage, run.Image)
		assert.Equal(t, []string{setupJobEnvBuildDir + "/envbuild"}, run.Command)
		assert.Equal(t, []string{
			"run",
			testSetupWorkDirArg,
			testSpecFileArg,
			"--build-secrets-dir=/var/run/rc/build-secrets",
		}, run.Args)
		assert.Empty(t, run.Env)
		require.NotNil(t, run.SecurityContext)
		assert.Nil(t, run.SecurityContext.RunAsNonRoot)
		require.NotNil(t, run.SecurityContext.RunAsUser)
		assert.Equal(t, int64(0), *run.SecurityContext.RunAsUser)
		require.NotNil(t, run.SecurityContext.AllowPrivilegeEscalation)
		assert.True(t, *run.SecurityContext.AllowPrivilegeEscalation)
		require.NotNil(t, run.SecurityContext.ReadOnlyRootFilesystem)
		assert.False(t, *run.SecurityContext.ReadOnlyRootFilesystem)
		assert.Nil(t, run.SecurityContext.Capabilities)
		assert.ElementsMatch(t, []string{
			setupJobEnvBuildVolumeName,
			setupJobPreparedVolumeName,
			setupJobOutputVolumeName,
			setupJobEnvSpecVolumeName,
			"build-secrets",
		}, setupJobMountNames(run), "the root setup never mounts registry credentials")
		for _, m := range run.VolumeMounts {
			if m.Name == setupJobEnvBuildVolumeName {
				assert.True(t, m.ReadOnly)
				assert.Equal(t, setupJobEnvBuildDir, m.MountPath)
			}
		}

		require.Len(t, podSpec.Containers, 1)
		publish := podSpec.Containers[0]
		assert.Equal(t, setupJobContainerName, publish.Name)
		assertSetupJobNonRootStage(t, publish)
		assert.Equal(t, "/dev/termination-log", publish.TerminationMessagePath)
		assert.Equal(t, corev1.TerminationMessageReadFile, publish.TerminationMessagePolicy)
		assert.Equal(t, []string{
			"publish",
			testSetupWorkDirArg,
			testSpecFileArg,
			"--env-repo=" + testEnvRepository,
			"--termination-log=/dev/termination-log",
			"--insecure-registry=true",
			"--docker-config-dir=/var/run/rc/docker",
			"--registry-ca-file=/var/run/rc/registry-ca/ca.crt",
		}, publish.Args)

		for _, c := range append(slices.Clone(podSpec.InitContainers), podSpec.Containers...) {
			for _, arg := range c.Args {
				assert.NotContains(t, arg, "--buildkit-addr", c.Name)
				assert.NotContains(t, arg, "--cache-repo", c.Name)
				assert.NotContains(t, arg, "--flatten", c.Name)
			}
		}
		for _, c := range []corev1.Container{
			run,
			publish,
		} {
			for _, arg := range c.Args {
				assert.NotContains(t, arg, "--setup-repo", c.Name, "only the prepare stage pushes overlays")
			}
		}
	})

	// ROOT CAUSE:
	//
	// The run stage executes user code as root and shared one writable work
	// dir with the credentialed prepare and publish stages. It could rewrite
	// prepare.json to change where publish pushes, or point run.json's layer
	// path (or make layer.tar a symlink) at publish's registry credential,
	// which publish would then push as a layer blob.
	//
	// The stages now share two volumes: prepared/ is written by prepare and
	// mounted read-only in run and publish; output/ is written by run and
	// mounted read-only in publish.
	t.Run("keeps trusted stage files out of the root stage's reach", func(t *testing.T) {
		t.Parallel()

		// The run stage executes user code as root. It may read what prepare
		// produced but never change it, and only publish may read what it
		// produced, read-only.
		job := mustRenderSetupJob(t, RenderSetupJobInput{
			SetupJob: &workspacesv1alpha1.WorkspaceSetupJob{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testSetupJobName,
					Namespace: testTenantA,
				},
				Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
					EnvSpecJSON: testValidEnvSpecJSON,
					Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
						EnvRepository: testEnvRepository,
					},
				},
			},
			JobName:       testSetupJobRenderName,
			BuildKey:      testSetupJobBuildKey,
			EnvBuildImage: testEnvBuildImage,
		})
		podSpec := job.Spec.Template.Spec

		type access struct {
			mounted  bool
			readOnly bool
		}
		accessOf := func(c corev1.Container, volume string) access {
			for _, m := range c.VolumeMounts {
				if m.Name == volume {
					return access{
						mounted:  true,
						readOnly: m.ReadOnly,
					}
				}
			}
			return access{}
		}
		prepare := findSetupJobContainer(t, podSpec.InitContainers, setupJobPrepareContainerName)
		run := findSetupJobContainer(t, podSpec.InitContainers, setupJobRunContainerName)
		publish := findSetupJobContainer(t, podSpec.Containers, setupJobContainerName)

		assert.Equal(t, access{mounted: true, readOnly: false}, accessOf(prepare, setupJobPreparedVolumeName))
		assert.Equal(t, access{}, accessOf(prepare, setupJobOutputVolumeName))
		assert.Equal(t, access{mounted: true, readOnly: true}, accessOf(run, setupJobPreparedVolumeName))
		assert.Equal(t, access{mounted: true, readOnly: false}, accessOf(run, setupJobOutputVolumeName))
		assert.Equal(t, access{mounted: true, readOnly: true}, accessOf(publish, setupJobPreparedVolumeName))
		assert.Equal(t, access{mounted: true, readOnly: true}, accessOf(publish, setupJobOutputVolumeName))
	})

	t.Run("delivers the EnvSpec as a file", func(t *testing.T) {
		t.Parallel()

		rendered := mustRenderSetupJob(t, RenderSetupJobInput{
			SetupJob: &workspacesv1alpha1.WorkspaceSetupJob{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testSetupJobName,
					Namespace: testTenantA,
				},
				Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
					EnvSpecJSON: testValidEnvSpecJSON,
					Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
						EnvRepository: testEnvRepository,
					},
				},
			},
			JobName:       testSetupJobRenderName,
			BuildKey:      testSetupJobBuildKey,
			EnvBuildImage: testEnvBuildImage,
		})

		podSpec := rendered.Spec.Template.Spec
		assert.Contains(t, podSpec.Volumes, corev1.Volume{
			Name: setupJobEnvSpecVolumeName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: testSetupJobRenderName + "-envspec",
					},
					Items: []corev1.KeyToPath{
						{
							Key:  testEnvSpecFileName,
							Path: testEnvSpecFileName,
						},
					},
				},
			},
		})

		stages := []corev1.Container{
			findSetupJobContainer(t, podSpec.InitContainers, setupJobPrepareContainerName),
			findSetupJobContainer(t, podSpec.InitContainers, setupJobRunContainerName),
			findSetupJobContainer(t, podSpec.Containers, setupJobContainerName),
		}
		for _, c := range stages {
			assert.Contains(t, c.VolumeMounts, corev1.VolumeMount{
				Name:      setupJobEnvSpecVolumeName,
				MountPath: "/var/run/rc/envspec",
				ReadOnly:  true,
			}, c.Name)
			require.GreaterOrEqual(t, len(c.Args), 2, c.Name)
			assert.Contains(t, c.Args[1:], testSpecFileArg, c.Name)
			for _, env := range c.Env {
				assert.NotEqual(t, "RC_ENVSPEC_JSON", env.Name, c.Name)
				assert.NotContains(t, env.Value, testValidEnvSpecJSON, c.Name)
			}
		}

		prepare := stages[0]
		for _, arg := range prepare.Args {
			assert.NotContains(t, arg, "--setup-repo", "setupRepository is unset")
		}
	})

	t.Run("omits the runtime class and pull secrets on the default runtime", func(t *testing.T) {
		t.Parallel()

		rendered := mustRenderSetupJob(t, RenderSetupJobInput{
			SetupJob: &workspacesv1alpha1.WorkspaceSetupJob{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testSetupJobName,
					Namespace: testTenantA,
				},
				Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
					EnvSpecJSON: testValidEnvSpecJSON,
					Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
						EnvRepository: testEnvRepository,
					},
				},
			},
			JobName:       testSetupJobRenderName,
			BuildKey:      testSetupJobBuildKey,
			EnvBuildImage: testEnvBuildImage,
		})

		podSpec := rendered.Spec.Template.Spec
		assert.Nil(t, podSpec.RuntimeClassName)
		assert.Empty(t, podSpec.ImagePullSecrets)
	})

	t.Run("requires a base image", func(t *testing.T) {
		t.Parallel()

		_, err := RenderSetupJob(RenderSetupJobInput{
			SetupJob: &workspacesv1alpha1.WorkspaceSetupJob{
				ObjectMeta: metav1.ObjectMeta{
					Name:      testSetupJobName,
					Namespace: testTenantA,
				},
			},
			JobName:       testSetupJobRenderName,
			EnvBuildImage: testEnvBuildImage,
		})
		require.Error(t, err)
	})
}

func TestRenderSetupJobEnvSpecConfigMap(t *testing.T) {
	t.Parallel()

	setupJob := &workspacesv1alpha1.WorkspaceSetupJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:      testSetupJobName,
			Namespace: testTenantA,
		},
		Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
			EnvSpecJSON: testValidEnvSpecJSON,
		},
	}

	cm := RenderSetupJobEnvSpecConfigMap(setupJob, testSetupJobRenderName, testSetupJobBuildKey)

	assert.Equal(t, testSetupJobRenderName+"-envspec", cm.Name)
	assert.Equal(t, testTenantA, cm.Namespace)
	assert.Equal(t, map[string]string{
		SetupJobManagedByLabel: SetupJobManagedByValue,
		SetupJobNameLabel:      testSetupJobName,
		SetupJobBuildKeyLabel:  testSetupJobBuildKey,
	}, cm.Labels)
	assert.Equal(t, map[string]string{
		testEnvSpecFileName: testValidEnvSpecJSON,
	}, cm.Data)
}

func TestSetupJobEnvSpecConfigMapName(t *testing.T) {
	t.Parallel()

	t.Run("fits the object name limit", func(t *testing.T) {
		t.Parallel()

		long := strings.Repeat("a", 300)
		name := SetupJobEnvSpecConfigMapName(long)
		assert.LessOrEqual(t, len(name), 253)
		assert.True(t, strings.HasSuffix(name, "-envspec"))
	})

	t.Run("appends the envspec suffix to the Job name", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, "rc-setup-abc-envspec", SetupJobEnvSpecConfigMapName("rc-setup-abc"))
	})
}

func renderRegistryCASetupJob(t *testing.T, key string) *batchv1.Job {
	t.Helper()

	return mustRenderSetupJob(t, RenderSetupJobInput{
		SetupJob: &workspacesv1alpha1.WorkspaceSetupJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:      testSetupJobName,
				Namespace: testTenantA,
			},
			Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
				EnvSpecJSON: testValidEnvSpecJSON,
				Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
					EnvRepository: testEnvRepository,
					RegistryCABundleRef: &workspacesv1alpha1.WorkspaceSetupJobConfigMapKeyRef{
						Name: testRegistryCAName,
						Key:  key,
					},
				},
			},
		},
		JobName:       testSetupJobRenderName,
		BuildKey:      testSetupJobBuildKey,
		EnvBuildImage: testEnvBuildImage,
	})
}

func TestRenderSetupJobRegistryCABundle(t *testing.T) {
	t.Parallel()

	t.Run("mounts the bundle into the publish stage", func(t *testing.T) {
		t.Parallel()

		rendered := renderRegistryCASetupJob(t, "root.pem")

		podSpec := rendered.Spec.Template.Spec
		assert.Contains(t, podSpec.Volumes, corev1.Volume{
			Name: testRegistryCAName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: testRegistryCAName,
					},
					Items: []corev1.KeyToPath{
						{
							Key:  "root.pem",
							Path: setupJobRegistryCAFileName,
						},
					},
				},
			},
		})
		c := podSpec.Containers[0]
		assert.Contains(t, c.VolumeMounts, corev1.VolumeMount{
			Name:      testRegistryCAName,
			MountPath: "/var/run/rc/registry-ca",
			ReadOnly:  true,
		})
		assert.Contains(t, c.Args, "--registry-ca-file=/var/run/rc/registry-ca/ca.crt")
	})

	t.Run("defaults the bundle key", func(t *testing.T) {
		t.Parallel()

		rendered := renderRegistryCASetupJob(t, "")

		var found *corev1.Volume
		for i := range rendered.Spec.Template.Spec.Volumes {
			if rendered.Spec.Template.Spec.Volumes[i].Name == testRegistryCAName {
				found = &rendered.Spec.Template.Spec.Volumes[i]
			}
		}
		require.NotNil(t, found)
		require.NotNil(t, found.ConfigMap)
		assert.Equal(t, []corev1.KeyToPath{
			{
				Key:  setupJobRegistryCADefaultKey,
				Path: setupJobRegistryCAFileName,
			},
		}, found.ConfigMap.Items)
	})
}

func TestDecodeAndApplyBuildResult(t *testing.T) {
	t.Parallel()

	res := report.BuildResult{
		Phase: report.BuildPhaseSucceeded,
		ResolvedEnv: &envspec.ResolvedEnv{
			BuildKey:    "bk123",
			ContentHash: "ch456",
			Image:       "registry.example.com/envs/demo@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
			Overlays: []envspec.ResolvedOverlay{
				{
					Name:      testSetupName,
					Image:     "registry.example.com/setups/py312@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
					MountPath: testSetupMountPath,
					Activation: &envspec.ActivationSpec{
						PathPrepend: []string{testSetupBinPath},
						Env: map[string]string{
							"CONDA_PREFIX": testSetupMountPath,
						},
					},
				},
			},
		},
		Steps: []report.BuildStepSummary{
			{
				Name:       "system",
				Status:     report.StepStatusCompleted,
				DurationMs: 1200,
			},
		},
		CacheStats: report.BuildCacheStats{
			TotalSteps: 2,
		},
		PhaseDurations: map[string]int64{
			"total": 1500,
		},
	}

	raw, err := json.Marshal(res)
	require.NoError(t, err)

	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "rc-setup-test-pod",
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: setupJobContainerName,
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{
							Message: string(raw),
						},
					},
				},
			},
		},
	}

	decoded, err := DecodeBuildResultFromPods([]corev1.Pod{pod})
	require.NoError(t, err)
	require.NotNil(t, decoded)

	var status workspacesv1alpha1.WorkspaceSetupJobStatus
	ApplyBuildResultToStatus(&status, decoded)
	assert.Equal(t, "bk123", status.BuildKey)
	assert.Equal(t, "ch456", status.ContentHash)
	require.NotNil(t, status.ResolvedEnv)
	assert.Equal(t, res.ResolvedEnv.Image, status.ResolvedEnv.Image)
	require.Len(t, status.ResolvedEnv.Overlays, 1)
	assert.Equal(t, testSetupName, status.ResolvedEnv.Overlays[0].Name)
	assert.Len(t, status.Steps, 1)
	assert.Equal(t, int64(1500), status.PhaseDurations["total"])
}

func renderCacheScopeSetupJob(t *testing.T, cacheScope string) *batchv1.Job {
	t.Helper()

	return mustRenderSetupJob(t, RenderSetupJobInput{
		SetupJob: &workspacesv1alpha1.WorkspaceSetupJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:      testSetupJobName,
				Namespace: testTenantA,
			},
			Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
				EnvSpecJSON: testValidEnvSpecJSON,
				CacheScope:  cacheScope,
				Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
					EnvRepository: testEnvRepository,
				},
			},
		},
		JobName:       testSetupJobRenderName,
		BuildKey:      testSetupJobBuildKey,
		EnvBuildImage: testEnvBuildImage,
	})
}

func TestRenderSetupJobCacheScope(t *testing.T) {
	t.Parallel()

	t.Run("scopes caches to the namespace by default", func(t *testing.T) {
		t.Parallel()

		rendered := renderCacheScopeSetupJob(t, "")

		prepare := findSetupJobContainer(t, rendered.Spec.Template.Spec.InitContainers, setupJobPrepareContainerName)
		assert.Contains(t, prepare.Args, "--cache-scope=namespace/"+testTenantA)
	})

	// ROOT CAUSE:
	//
	// spec.cacheScope replaced the namespace default, so a job could name
	// another namespace's scope and reuse or overwrite the images it built,
	// including ones built with its build secrets.
	//
	// An explicit scope now only narrows the job's namespace scope.
	t.Run("keeps an explicit scope inside the namespace", func(t *testing.T) {
		t.Parallel()

		rendered := renderCacheScopeSetupJob(t, "principal/user-1")

		prepare := findSetupJobContainer(t, rendered.Spec.Template.Spec.InitContainers, setupJobPrepareContainerName)
		assert.Contains(t, prepare.Args, "--cache-scope=namespace/"+testTenantA+"/principal/user-1")
	})

	// ROOT CAUSE: same as "keeps an explicit scope inside the namespace".
	t.Run("cannot reach another namespace's scope", func(t *testing.T) {
		t.Parallel()

		// A job in one namespace naming another namespace's scope must not
		// share that namespace's artifacts.
		rendered := renderCacheScopeSetupJob(t, "namespace/team-b")

		prepare := findSetupJobContainer(t, rendered.Spec.Template.Spec.InitContainers, setupJobPrepareContainerName)
		assert.NotContains(t, prepare.Args, "--cache-scope=namespace/team-b")
		assert.Contains(t, prepare.Args, "--cache-scope=namespace/"+testTenantA+"/namespace/team-b")
	})
}

func renderPlatformTestJob(t *testing.T, baseImage string, platform envspec.PlatformSpec) corev1.PodSpec {
	t.Helper()

	return mustRenderSetupJob(t, RenderSetupJobInput{
		SetupJob: &workspacesv1alpha1.WorkspaceSetupJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:      testSetupJobName,
				Namespace: testTenantA,
			},
			Spec: workspacesv1alpha1.WorkspaceSetupJobSpec{
				EnvSpecJSON: testValidEnvSpecJSON,
				Output: workspacesv1alpha1.WorkspaceSetupJobOutput{
					EnvRepository: testEnvRepository,
				},
			},
		},
		JobName:       testSetupJobRenderName,
		BuildKey:      testSetupJobBuildKey,
		EnvBuildImage: testEnvBuildImage,
		BaseImage:     baseImage,
		Platform:      platform,
	}).Spec.Template.Spec
}

func TestRenderSetupJobPlatform(t *testing.T) {
	t.Parallel()

	// ROOT CAUSE:
	//
	// The stages took os and arch from the WorkspaceSetupJob target, whose
	// defaulted arch could disagree with the EnvSpec and append arm64 binaries
	// to an amd64 base, and the setup Pod had no node selector.
	//
	// The setup Pod now runs on a node of the EnvSpec platform, and prepare and
	// publish receive that platform.
	t.Run("runs on a node of the EnvSpec platform", func(t *testing.T) {
		t.Parallel()

		// The captured layer is appended to the base image of the EnvSpec
		// platform, so the setup must run on a node of that platform.
		podSpec := renderPlatformTestJob(t, testBaseImage, envspec.PlatformSpec{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchARM64,
		})

		assert.Equal(t, map[string]string{
			corev1.LabelOSStable:   envspec.PlatformOSLinux,
			corev1.LabelArchStable: envspec.PlatformArchARM64,
		}, podSpec.NodeSelector)
	})

	// ROOT CAUSE:
	//
	// The run stage used the default pull policy for the base image. prepare
	// resolves a tag to its current digest and publish appends to that digest,
	// so a stale cached tag on the node put the layer on another base.
	//
	// A base image referenced by tag is now pulled every time; one pinned by
	// digest is pulled only when missing.
	t.Run("pulls a tagged base image every time", func(t *testing.T) {
		t.Parallel()

		// prepare resolves the tag's current digest and publish appends to it; a
		// stale cached tag on the node would put the layer on another base.
		platform := envspec.PlatformSpec{
			OS:   envspec.PlatformOSLinux,
			Arch: envspec.PlatformArchAMD64,
		}
		tagged := renderPlatformTestJob(t, "registry.example.com/library/ubuntu:24.04", platform)
		pinned := renderPlatformTestJob(t, "registry.example.com/library/ubuntu@sha256:"+strings.Repeat("a", 64), platform)

		run := findSetupJobContainer(t, tagged.InitContainers, setupJobRunContainerName)
		assert.Equal(t, corev1.PullAlways, run.ImagePullPolicy)
		run = findSetupJobContainer(t, pinned.InitContainers, setupJobRunContainerName)
		assert.Equal(t, corev1.PullIfNotPresent, run.ImagePullPolicy)
	})
}
