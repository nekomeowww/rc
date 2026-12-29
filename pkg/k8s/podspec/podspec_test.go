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

package podspec_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/pkg/k8s/podspec"
)

const (
	testNamespace = "default"
	testEchoCmd   = "echo"
)

func TestVolumeDeclConstructors(t *testing.T) {
	t.Parallel()

	t.Run("PVC always forces ReadOnly false on the volume source", func(t *testing.T) {
		t.Parallel()

		vol := podspec.PVC("home", "ws-home-pvc").Volume()
		require.NotNil(t, vol.PersistentVolumeClaim)
		assert.Equal(t, "home", vol.Name)
		assert.Equal(t, "ws-home-pvc", vol.PersistentVolumeClaim.ClaimName)
		assert.False(t, vol.PersistentVolumeClaim.ReadOnly)
	})

	t.Run("EmptyDir and Tmpfs configure expected storage medium and size limit", func(t *testing.T) {
		t.Parallel()

		empty := podspec.EmptyDir("scratch").Volume()
		require.NotNil(t, empty.EmptyDir)
		assert.Equal(t, corev1.StorageMediumDefault, empty.EmptyDir.Medium)
		assert.Nil(t, empty.EmptyDir.SizeLimit)

		tmp := podspec.Tmpfs("kopia-tmp", resource.MustParse("1Gi")).Volume()
		require.NotNil(t, tmp.EmptyDir)
		assert.Equal(t, corev1.StorageMediumMemory, tmp.EmptyDir.Medium)
		require.NotNil(t, tmp.EmptyDir.SizeLimit)
		assert.Equal(t, resource.MustParse("1Gi"), *tmp.EmptyDir.SizeLimit)
	})

	t.Run("ConfigMap, Secret, HostPath, Image, and Projected construct valid volumes", func(t *testing.T) {
		t.Parallel()

		cm := podspec.ConfigMap(
			"cfg",
			"app-config",
			podspec.WithConfigMapDefaultMode(0o644),
			podspec.WithConfigMapOptional(true),
			podspec.WithConfigMapItems(corev1.KeyToPath{
				Key:  "config.yaml",
				Path: "config.yaml",
			}),
		).Volume()
		require.NotNil(t, cm.ConfigMap)
		assert.Equal(t, "app-config", cm.ConfigMap.Name)
		require.NotNil(t, cm.ConfigMap.DefaultMode)
		assert.Equal(t, int32(0o644), *cm.ConfigMap.DefaultMode)
		require.NotNil(t, cm.ConfigMap.Optional)
		assert.True(t, *cm.ConfigMap.Optional)
		assert.Len(t, cm.ConfigMap.Items, 1)

		sec := podspec.Secret("creds", "my-secret", 0o400, corev1.KeyToPath{
			Key:  "token",
			Path: "token",
		}).Volume()
		require.NotNil(t, sec.Secret)
		assert.Equal(t, "my-secret", sec.Secret.SecretName)
		require.NotNil(t, sec.Secret.DefaultMode)
		assert.Equal(t, int32(0o400), *sec.Secret.DefaultMode)
		assert.Len(t, sec.Secret.Items, 1)

		hp := podspec.HostPath("dev-fuse", "/dev/fuse", corev1.HostPathCharDev).Volume()
		require.NotNil(t, hp.HostPath)
		assert.Equal(t, "/dev/fuse", hp.HostPath.Path)
		require.NotNil(t, hp.HostPath.Type)
		assert.Equal(t, corev1.HostPathCharDev, *hp.HostPath.Type)

		img := podspec.Image("tools", "ghcr.io/example/tools:v1", corev1.PullIfNotPresent).Volume()
		require.NotNil(t, img.Image)
		assert.Equal(t, "ghcr.io/example/tools:v1", img.Image.Reference)
		assert.Equal(t, corev1.PullIfNotPresent, img.Image.PullPolicy)

		proj := podspec.Projected("projected", corev1.VolumeProjection{
			Secret: &corev1.SecretProjection{
				Name: "proj-secret",
			},
		}).Volume()
		require.NotNil(t, proj.Projected)
		assert.Len(t, proj.Projected.Sources, 1)
	})
}

func TestPodBuilder(t *testing.T) {
	t.Parallel()

	t.Run("deduplicates shared volumes and isolates init container mounts from main containers", func(t *testing.T) {
		t.Parallel()

		homeVol := podspec.PVC("home", "ws-home")
		credsVol := podspec.Secret("creds", "ws-creds", 0o400)
		tmpVol := podspec.Tmpfs("tmp", resource.MustParse("512Mi"))

		pod, err := podspec.NewPod(func(p *podspec.Pod) {
			p.RestartPolicy(corev1.RestartPolicyOnFailure)
			p.DisableServiceAccountToken()
			p.DisableServiceLinks()
			p.TerminationGracePeriodSeconds(0)
			p.HostUsers(false)
			p.RuntimeClassName("kata")
			p.ServiceAccountName("runner-sa")
			p.Resources(&corev1.ResourceRequirements{
				Limits: corev1.ResourceList{
					corev1.ResourceCPU: resource.MustParse("2"),
				},
			})
			p.Scheduling(func(s *podspec.Scheduling) {
				s.NodeSelector(map[string]string{
					"pool": "workers",
				})
				s.NodeName("node-1")
			})
			p.InitContainer("restore", "kopia/kopia:latest", func(c *podspec.Container) {
				c.Command("/bin/sh", "-c")
				c.Args("echo restore")
				c.Env(corev1.EnvVar{
					Name:  "MODE",
					Value: "restore",
				})
				c.EnvFromSecret("ws-creds")
				c.WorkingDir("/tmp")
				c.NativeSidecar()
				c.StartupProbe(&corev1.Probe{
					PeriodSeconds: 1,
				})
				c.ReadinessProbe(&corev1.Probe{
					PeriodSeconds: 5,
				})
				c.Attach(
					homeVol.Mount("/home"),
					credsVol.Mount("/var/run/creds", podspec.ReadOnly(), podspec.SubPath("token")),
					tmpVol.Mount("/tmp/kopia", podspec.Propagation(corev1.MountPropagationHostToContainer)),
				)
			})
			p.Container("runner", "ghcr.io/example/runner:latest", func(c *podspec.Container) {
				c.ImagePullPolicy(corev1.PullAlways)
				c.Resources(corev1.ResourceRequirements{
					Requests: corev1.ResourceList{
						corev1.ResourceCPU: resource.MustParse("100m"),
					},
				})
				c.Attach(homeVol.Mount("/home/agent", podspec.ReadOnly()))
			})
		}).BuildPod(metav1.ObjectMeta{
			Name:      "ws-pod",
			Namespace: testNamespace,
		})
		require.NoError(t, err)

		assert.Equal(t, "ws-pod", pod.Name)
		assert.Equal(t, testNamespace, pod.Namespace)
		require.NotNil(t, pod.Spec.HostUsers)
		assert.False(t, *pod.Spec.HostUsers)
		require.NotNil(t, pod.Spec.RuntimeClassName)
		assert.Equal(t, "kata", *pod.Spec.RuntimeClassName)
		require.NotNil(t, pod.Spec.Resources)
		assert.Equal(t, "node-1", pod.Spec.NodeName)
		assert.Equal(t, "runner-sa", pod.Spec.ServiceAccountName)

		// homeVol was attached to both init and main containers, so Volumes must deduplicate it.
		require.Len(t, pod.Spec.Volumes, 3)
		assert.Equal(t, "home", pod.Spec.Volumes[0].Name)
		assert.Equal(t, "creds", pod.Spec.Volumes[1].Name)
		assert.Equal(t, "tmp", pod.Spec.Volumes[2].Name)
		assert.False(t, pod.Spec.Volumes[0].PersistentVolumeClaim.ReadOnly)

		// Init container has all 3 mounts and Native Sidecar restart policy.
		require.Len(t, pod.Spec.InitContainers, 1)
		assert.Len(t, pod.Spec.InitContainers[0].VolumeMounts, 3)
		require.NotNil(t, pod.Spec.InitContainers[0].RestartPolicy)
		assert.Equal(t, corev1.ContainerRestartPolicyAlways, *pod.Spec.InitContainers[0].RestartPolicy)
		assert.Equal(t, "/tmp", pod.Spec.InitContainers[0].WorkingDir)
		require.NotNil(t, pod.Spec.InitContainers[0].StartupProbe)
		require.NotNil(t, pod.Spec.InitContainers[0].ReadinessProbe)

		// Main container ONLY has its own /home/agent mount — creds and tmp did not leak.
		require.Len(t, pod.Spec.Containers, 1)
		require.Len(t, pod.Spec.Containers[0].VolumeMounts, 1)
		assert.Equal(t, "home", pod.Spec.Containers[0].VolumeMounts[0].Name)
		assert.Equal(t, "/home/agent", pod.Spec.Containers[0].VolumeMounts[0].MountPath)
		assert.True(t, pod.Spec.Containers[0].VolumeMounts[0].ReadOnly)
		assert.Equal(t, corev1.PullAlways, pod.Spec.Containers[0].ImagePullPolicy)
	})

	t.Run("Extend and OverrideContainer derive templates without mutating base", func(t *testing.T) {
		t.Parallel()

		base := podspec.NewPod(func(p *podspec.Pod) {
			p.RestartPolicy(corev1.RestartPolicyOnFailure)
			p.DisableServiceAccountToken()
			p.InitContainer("setup", "busybox:1", func(c *podspec.Container) {
				c.Command(testEchoCmd, "base-init")
			})
			p.Container("worker", "runner:v1", func(c *podspec.Container) {
				c.Command("run", "base")
				c.Env(corev1.EnvVar{
					Name:  "BASE",
					Value: "1",
				})
			})
		})

		derived := base.Extend(func(p *podspec.Pod) {
			p.RestartPolicy(corev1.RestartPolicyAlways)
			p.OverrideInitContainer("setup", func(c *podspec.Container) {
				c.Command(testEchoCmd, "derived-init")
			})
			p.OverrideContainer("worker", func(c *podspec.Container) {
				c.Name("worker-v2")
				c.Image("runner:v2")
				c.Command("run", "derived")
				c.Env(corev1.EnvVar{
					Name:  "EXTRA",
					Value: "2",
				})
			})
		})

		baseSpec, err := base.BuildSpec()
		require.NoError(t, err)
		derivedSpec, err := derived.BuildSpec()
		require.NoError(t, err)

		// Base template must be untouched.
		assert.Equal(t, corev1.RestartPolicyOnFailure, baseSpec.RestartPolicy)
		assert.Equal(t, []string{testEchoCmd, "base-init"}, baseSpec.InitContainers[0].Command)
		assert.Equal(t, "worker", baseSpec.Containers[0].Name)
		assert.Equal(t, "runner:v1", baseSpec.Containers[0].Image)
		assert.Equal(t, []string{"run", "base"}, baseSpec.Containers[0].Command)
		assert.Len(t, baseSpec.Containers[0].Env, 1)

		// Derived template reflects all overrides.
		assert.Equal(t, corev1.RestartPolicyAlways, derivedSpec.RestartPolicy)
		assert.Equal(t, []string{testEchoCmd, "derived-init"}, derivedSpec.InitContainers[0].Command)
		assert.Equal(t, "worker-v2", derivedSpec.Containers[0].Name)
		assert.Equal(t, "runner:v2", derivedSpec.Containers[0].Image)
		assert.Equal(t, []string{"run", "derived"}, derivedSpec.Containers[0].Command)
		assert.Len(t, derivedSpec.Containers[0].Env, 2)
	})

	t.Run("errors when OverrideContainer or OverrideInitContainer targets a missing name", func(t *testing.T) {
		t.Parallel()

		_, err := podspec.NewPod(func(p *podspec.Pod) {
			p.Container("main", "img", nil)
			p.OverrideContainer("missing", func(c *podspec.Container) {
				c.Image("other")
			})
		}).BuildSpec()
		require.Error(t, err)
		assert.Contains(t, err.Error(), `container "missing" not found`)

		_, err = podspec.NewPod(func(p *podspec.Pod) {
			p.OverrideInitContainer("missing-init", func(c *podspec.Container) {
				c.Image("other")
			})
		}).BuildSpec()
		require.Error(t, err)
		assert.Contains(t, err.Error(), `init container "missing-init" not found`)
	})

	t.Run("errors on conflicting VolumeSource for same volume name", func(t *testing.T) {
		t.Parallel()

		volA := podspec.PVC("data", "claim-a")
		volB := podspec.PVC("data", "claim-b")

		_, err := podspec.NewPod(func(p *podspec.Pod) {
			p.InitContainer("init", "img", func(c *podspec.Container) {
				c.Attach(volA.Mount("/a"))
			})
			p.Container("main", "img", func(c *podspec.Container) {
				c.Attach(volB.Mount("/b"))
			})
		}).BuildSpec()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "conflicting VolumeSource")
	})

	t.Run("errors on duplicate mountPath in the same container", func(t *testing.T) {
		t.Parallel()

		volA := podspec.EmptyDir("a")
		volB := podspec.EmptyDir("b")

		_, err := podspec.NewPod(func(p *podspec.Pod) {
			p.Container("main", "img", func(c *podspec.Container) {
				c.Attach(
					volA.Mount("/shared"),
					volB.Mount("/shared"),
				)
			})
		}).BuildSpec()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duplicate mountPath")
	})

	t.Run("errors on duplicate devicePath in the same container", func(t *testing.T) {
		t.Parallel()

		volA := podspec.PVC("a", "claim-a")
		volB := podspec.PVC("b", "claim-b")

		_, err := podspec.NewPod(func(p *podspec.Pod) {
			p.Container("main", "img", func(c *podspec.Container) {
				c.Attach(
					volA.Device("/dev/blk0"),
					volB.Device("/dev/blk0"),
				)
			})
		}).BuildSpec()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duplicate devicePath")
	})

	t.Run("errors on duplicate container name across init and main containers", func(t *testing.T) {
		t.Parallel()

		_, err := podspec.NewPod(func(p *podspec.Pod) {
			p.InitContainer("dup", "img", nil)
			p.Container("dup", "img", nil)
		}).BuildSpec()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duplicate container name")
	})

	t.Run("Ports, EnvFrom, and Containers append deep copies and register extra volumes", func(t *testing.T) {
		t.Parallel()

		extraVol := podspec.EmptyDir("sidecar-scratch")
		envSource := corev1.EnvFromSource{
			ConfigMapRef: &corev1.ConfigMapEnvSource{
				Name: "app-env",
			},
		}
		port := corev1.ContainerPort{
			Name:          "http",
			ContainerPort: 8080,
			Protocol:      corev1.ProtocolTCP,
		}
		sidecar := corev1.Container{
			Name:  "sidecar",
			Image: "sidecar:v1",
			VolumeMounts: []corev1.VolumeMount{
				{
					Name:      "sidecar-scratch",
					MountPath: "/scratch",
				},
			},
		}

		spec, err := podspec.NewPod(func(p *podspec.Pod) {
			p.Container("main", "app:v1", func(c *podspec.Container) {
				c.Ports(port)
				c.EnvFrom(envSource)
			})
			p.Containers(podspec.FromContainer(sidecar, extraVol))
		}).BuildSpec()
		require.NoError(t, err)

		// Mutate inputs after building to verify deep copies.
		const mutatedValue = "mutated"

		envSource.ConfigMapRef.Name = mutatedValue
		port.Name = mutatedValue
		sidecar.Image = mutatedValue

		require.Len(t, spec.Containers, 2)
		require.Len(t, spec.Containers[0].Ports, 1)
		assert.Equal(t, "http", spec.Containers[0].Ports[0].Name)
		assert.Equal(t, int32(8080), spec.Containers[0].Ports[0].ContainerPort)
		require.Len(t, spec.Containers[0].EnvFrom, 1)
		require.NotNil(t, spec.Containers[0].EnvFrom[0].ConfigMapRef)
		assert.Equal(t, "app-env", spec.Containers[0].EnvFrom[0].ConfigMapRef.Name)

		assert.Equal(t, "sidecar", spec.Containers[1].Name)
		assert.Equal(t, "sidecar:v1", spec.Containers[1].Image)
		require.Len(t, spec.Volumes, 1)
		assert.Equal(t, "sidecar-scratch", spec.Volumes[0].Name)
	})
}

func TestJobBuilder(t *testing.T) {
	t.Parallel()

	basePod := podspec.NewPod(func(p *podspec.Pod) {
		p.RestartPolicy(corev1.RestartPolicyOnFailure)
		p.DisableServiceAccountToken()
	})

	baseJob := podspec.NewJob(
		metav1.ObjectMeta{
			Name:      "base-job",
			Namespace: testNamespace,
		},
		func(j *podspec.Job) {
			j.BackoffLimit(2)
			j.ActiveDeadlineSeconds(1800)
			j.TTLSecondsAfterFinished(300)
			j.Parallelism(1)
			j.Completions(1)
			j.PodFrom(
				basePod,
				metav1.ObjectMeta{
					Annotations: map[string]string{
						"karpenter.sh/do-not-disrupt": "true",
					},
				},
				func(p *podspec.Pod) {
					p.Container("worker", "busybox", func(c *podspec.Container) {
						c.Command(testEchoCmd, "base")
					})
				},
			)
		},
	)

	derivedJob := baseJob.Extend(func(j *podspec.Job) {
		j.Meta(metav1.ObjectMeta{
			Name:      "derived-job",
			Namespace: testNamespace,
		})
		j.ExtendPod(func(p *podspec.Pod) {
			p.OverrideContainer("worker", func(c *podspec.Container) {
				c.Command(testEchoCmd, "derived")
			})
		})
	})

	builtBase, err := baseJob.Build()
	require.NoError(t, err)
	builtDerived, err := derivedJob.Build()
	require.NoError(t, err)

	assert.Equal(t, "base-job", builtBase.Name)
	assert.Equal(t, []string{testEchoCmd, "base"}, builtBase.Spec.Template.Spec.Containers[0].Command)
	require.NotNil(t, builtBase.Spec.BackoffLimit)
	assert.Equal(t, int32(2), *builtBase.Spec.BackoffLimit)
	require.NotNil(t, builtBase.Spec.ActiveDeadlineSeconds)
	assert.Equal(t, int64(1800), *builtBase.Spec.ActiveDeadlineSeconds)
	require.NotNil(t, builtBase.Spec.TTLSecondsAfterFinished)
	assert.Equal(t, int32(300), *builtBase.Spec.TTLSecondsAfterFinished)
	assert.Equal(t, "true", builtBase.Spec.Template.Annotations["karpenter.sh/do-not-disrupt"])

	assert.Equal(t, "derived-job", builtDerived.Name)
	assert.Equal(t, []string{testEchoCmd, "derived"}, builtDerived.Spec.Template.Spec.Containers[0].Command)

	assert.Equal(t, builtDerived, derivedJob.MustBuild())
	assert.NotPanics(t, func() {
		spec := basePod.MustBuildSpec()
		assert.Equal(t, corev1.RestartPolicyOnFailure, spec.RestartPolicy)

		pod := basePod.MustBuildPod(metav1.ObjectMeta{Name: "p"})
		assert.Equal(t, "p", pod.Name)
	})

	invalidPod := podspec.NewPod(func(p *podspec.Pod) {
		p.OverrideContainer("missing", nil)
	})
	assert.Panics(t, func() { _ = invalidPod.MustBuildSpec() })
	assert.Panics(t, func() { _ = invalidPod.MustBuildPod(metav1.ObjectMeta{}) })
	assert.Panics(t, func() {
		_ = podspec.NewJob(metav1.ObjectMeta{}, func(j *podspec.Job) {
			j.PodFrom(invalidPod, metav1.ObjectMeta{}, nil)
		}).MustBuild()
	})
}

func TestAudit(t *testing.T) {
	t.Parallel()

	priv := true
	hpVol := podspec.HostPath("fuse", "/dev/fuse", corev1.HostPathCharDev)
	secVol := podspec.Secret("creds", "archive-creds", 0o400)
	projVol := podspec.Projected("extra", corev1.VolumeProjection{
		Secret: &corev1.SecretProjection{
			Name: "tls-secret",
		},
	})

	spec, err := podspec.NewPod(func(p *podspec.Pod) {
		p.InitContainer("mount-home", "rc-kube:test", func(c *podspec.Container) {
			c.SecurityContext(&corev1.SecurityContext{
				Privileged: &priv,
			})
			c.Attach(
				hpVol.Mount("/dev/fuse"),
				secVol.Mount("/run/creds", podspec.ReadOnly()),
				projVol.Mount("/run/extra", podspec.ReadOnly()),
			)
		})
		p.Container("app", "runner:test", nil)
	}).BuildSpec()
	require.NoError(t, err)

	summary := podspec.Audit(spec)
	assert.Equal(t, []string{"mount-home"}, summary.PrivilegedContainers)
	require.Len(t, summary.HostPaths, 1)
	assert.Equal(t, "fuse", summary.HostPaths[0].VolumeName)
	assert.Equal(t, "/dev/fuse", summary.HostPaths[0].Path)
	assert.Equal(t, corev1.HostPathCharDev, summary.HostPaths[0].Type)
	assert.Equal(t, []string{"mount-home"}, summary.HostPaths[0].Containers)
	assert.Equal(t, []string{"archive-creds", "tls-secret"}, summary.SecretMounts["mount-home"])
	assert.NotContains(t, summary.SecretMounts, "app")
}

func TestAuditPermissions(t *testing.T) {
	t.Parallel()

	t.Run("accepts non-root Pod with FSGroup, 0440 Secrets, and PVC.ReadOnly=false", func(t *testing.T) {
		t.Parallel()

		uid := int64(1000)
		nonRoot := true
		secVol := podspec.Secret("token", "my-token", 0)
		projVol := podspec.ProjectedWithMode("spiffe", podspec.SecretFileMode, corev1.VolumeProjection{
			PodCertificate: &corev1.PodCertificateProjection{SignerName: "example.com/signer", KeyType: "ECDSAP256"},
		})
		pvcVol := podspec.PVC("data", "my-pvc")

		spec, err := podspec.NewPod(func(p *podspec.Pod) {
			p.SecurityContext(&corev1.PodSecurityContext{
				RunAsNonRoot: &nonRoot,
				RunAsUser:    &uid,
				RunAsGroup:   &uid,
				FSGroup:      &uid,
			})
			p.Container("app", "runner:test", func(c *podspec.Container) {
				c.Attach(
					secVol.Mount("/run/token", podspec.ReadOnly()),
					projVol.Mount("/run/spiffe", podspec.ReadOnly()),
					pvcVol.Mount("/data"),
				)
			})
		}).BuildSpec()
		require.NoError(t, err)

		summary := podspec.Audit(spec)
		assert.Empty(t, summary.PermissionIssues)
	})

	t.Run("flags world-readable Secrets, missing FSGroup, and PVC.ReadOnly=true", func(t *testing.T) {
		t.Parallel()

		nonRoot := true
		worldMode := int32(0o644)
		spec := corev1.PodSpec{
			SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: &nonRoot},
			Containers: []corev1.Container{{
				Name:  "app",
				Image: "runner:test",
				VolumeMounts: []corev1.VolumeMount{
					{Name: "raw-secret", MountPath: "/run/s", ReadOnly: true},
					{Name: "tight-secret", MountPath: "/run/t", ReadOnly: true},
					{Name: "ro-pvc", MountPath: "/ro", ReadOnly: true},
					{Name: "rw-pvc", MountPath: "/rw"},
				},
			}},
			Volumes: []corev1.Volume{
				{Name: "raw-secret", Secret: &corev1.SecretVolumeSource{SecretName: "s", DefaultMode: &worldMode}},
				{Name: "tight-secret", Secret: &corev1.SecretVolumeSource{SecretName: "t", DefaultMode: new(podspec.SecretFileMode)}},
				{Name: "ro-pvc", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "ro", ReadOnly: true}},
				{Name: "rw-pvc", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "rw"}},
			},
		}

		summary := podspec.Audit(spec)
		assert.Len(t, summary.PermissionIssues, 4)
	})
}
