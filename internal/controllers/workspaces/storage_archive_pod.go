package workspaces

import (
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	archiveJobActiveDeadlineSeconds = int64(1800)

	// kopiaConnectPreamble builds the positional argument list ("$@") shared by
	// both archive push and restore scripts in POSIX /bin/sh (dash in the kopia
	// image, so pipefail is intentionally omitted).
	//   - --override-hostname/--override-username pin every Job and Workspace Pod
	//     to the same logical kopia source (rc@workspace) so incremental
	//     deduplication and snapshot lookup work across ephemeral Pod names.
	//   - All dynamic target values come from env vars rather than Go string
	//     interpolation to avoid shell injection.
	kopiaConnectPreamble = `set -- --override-hostname=workspace --override-username=rc --no-check-for-updates \
  --bucket="$ARCHIVE_BUCKET" --region="$ARCHIVE_REGION" --prefix="$ARCHIVE_PREFIX"
if [ -n "${ARCHIVE_ENDPOINT:-}" ]; then
  set -- "$@" --endpoint="$ARCHIVE_ENDPOINT"
fi
if [ "${ARCHIVE_DISABLE_TLS:-}" = "true" ]; then
  set -- "$@" --disable-tls
fi
`

	// archivePushScript runs inside the archive Job Pod to back up the suspended
	// Workspace's /home PVC to S3:
	//  1. Connects to the per-Workspace kopia repo, initializing it on first run.
	//  2. Applies global policy (zstd-fastest compression, keep only the latest 2
	//     snapshots, and exclude rebuildable package/download caches).
	//  3. Creates an incremental snapshot and writes the resulting snapshot ID to
	//     /dev/termination-log so the controller can store it for direct restore.
	archivePushScript = "set -eu\n" + kopiaConnectPreamble + `kopia repository connect s3 "$@" || kopia repository create s3 "$@"
kopia policy set --global \
  --compression=zstd-fastest \
  --keep-latest=2 \
  --keep-hourly=0 \
  --keep-daily=0 \
  --keep-weekly=0 \
  --keep-monthly=0 \
  --keep-annual=0 \
  --add-ignore=.cache \
  --add-ignore=.npm/_cacache \
  --add-ignore=.pnpm-store \
  --add-ignore=.cargo/registry/cache \
  --add-ignore=__pycache__ >/dev/null 2>&1 || true
out="$(kopia snapshot create "$ARCHIVE_HOME_DIR" --json)"
snap_id="$(printf '%s\n' "$out" | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | tail -n 1)"
if [ -n "$snap_id" ]; then
  printf '%s' "$snap_id" > /dev/termination-log
fi
`

	// archiveRestoreScript runs as the first initContainer of a waking Workspace
	// Pod to repopulate a freshly created /home PVC from S3:
	//  1. Exits immediately if $ARCHIVE_RESTORE_MARKER exists so container
	//     restarts never re-download or overwrite new user writes.
	//  2. Connects to the kopia repo and restores directly by $ARCHIVE_SNAPSHOT_ID
	//     (skipping an extra `kopia snapshot list` round-trip when known).
	//  3. Uses --skip-owners because the initContainer runs as the non-root
	//     Workspace UID and cannot chown restored files, then writes the marker.
	archiveRestoreScript = `set -eu
if [ -f "$ARCHIVE_RESTORE_MARKER" ]; then
  exit 0
fi
` + kopiaConnectPreamble + `kopia repository connect s3 "$@"
snap_id="${ARCHIVE_SNAPSHOT_ID:-}"
if [ -z "$snap_id" ] || [ "$snap_id" = "latest" ]; then
  snap_id="$(kopia snapshot list --all --json | sed -n 's/.*"id"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | tail -n 1)"
fi
if [ -n "$snap_id" ]; then
  kopia snapshot restore --skip-owners --parallel=16 "$snap_id" "$ARCHIVE_HOME_DIR"
fi
touch "$ARCHIVE_RESTORE_MARKER"
`
)

func (t archiveTarget) kopiaEnv() []corev1.EnvVar {
	host, tlsDisabled := t.normalizedEndpoint()

	env := []corev1.EnvVar{
		{
			Name:  "KOPIA_CONFIG_PATH",
			Value: "/tmp/kopia/repository.config",
		},
		{
			Name:  "KOPIA_CACHE_DIRECTORY",
			Value: "/tmp/kopia/cache",
		},
		{
			Name:  "KOPIA_LOG_DIR",
			Value: "/tmp/kopia/logs",
		},
		{
			Name:  "KOPIA_CHECK_FOR_UPDATES",
			Value: "false",
		},
		{
			Name:  "ARCHIVE_BUCKET",
			Value: t.bucket,
		},
		{
			Name:  "ARCHIVE_REGION",
			Value: t.region,
		},
		{
			Name:  "ARCHIVE_PREFIX",
			Value: t.prefix + "/",
		},
		{
			Name:  "ARCHIVE_HOME_DIR",
			Value: archiveHomeMountPath,
		},
		{
			Name:  "ARCHIVE_RESTORE_MARKER",
			Value: archiveRestoreMarkerPath,
		},
	}
	if host != "" {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_ENDPOINT",
			Value: host,
		})
	}

	if tlsDisabled {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_DISABLE_TLS",
			Value: hotMountLabelValue,
		})
	}

	if t.snapshotID != "" {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_SNAPSHOT_ID",
			Value: t.snapshotID,
		})
	}

	return env
}

func kopiaContainerResources() corev1.ResourceRequirements {
	return corev1.ResourceRequirements{
		Requests: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("100m"),
			corev1.ResourceMemory: resource.MustParse("256Mi"),
		},
		Limits: corev1.ResourceList{
			corev1.ResourceCPU:    resource.MustParse("2"),
			corev1.ResourceMemory: resource.MustParse("1Gi"),
		},
	}
}

func archivePodMeta(workspace *workspacesv1alpha1.Workspace, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Name:      name,
		Namespace: workspace.Namespace,
		Labels: map[string]string{
			workspaceManagedByLabel: workspace.Name,
		},
		Annotations: map[string]string{
			karpenterDoNotDisruptKey: hotMountLabelValue,
		},
	}
}

func archiveHomeVolume(homeClaimName string, readOnly bool) corev1.Volume {
	return corev1.Volume{
		Name: archiveHomeVolumeName,
		PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
			ClaimName: homeClaimName,
			ReadOnly:  readOnly,
		},
	}
}

func archiveHomeMount(readOnly bool) corev1.VolumeMount {
	return corev1.VolumeMount{
		Name:      archiveHomeVolumeName,
		MountPath: archiveHomeMountPath,
		ReadOnly:  readOnly,
	}
}

func buildArchiveHoldPod(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	cfg StorageArchiveConfig,
) *corev1.Pod {
	gracePeriod := int64(0)

	return &corev1.Pod{
		ObjectMeta: archivePodMeta(workspace, archiveHoldPodName(workspace)),
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyAlways,
			TerminationGracePeriodSeconds: &gracePeriod,
			AutomountServiceAccountToken:  boolPointer(false),
			NodeSelector:                  workspace.Spec.NodeSelector,
			Tolerations:                   workspace.Spec.Tolerations,
			Affinity:                      workspace.Spec.Affinity,
			Containers: []corev1.Container{
				{
					Name:  "hold",
					Image: cfg.holdImage(),
					Resources: corev1.ResourceRequirements{
						Requests: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("1m"),
							corev1.ResourceMemory: resource.MustParse("4Mi"),
						},
						Limits: corev1.ResourceList{
							corev1.ResourceCPU:    resource.MustParse("10m"),
							corev1.ResourceMemory: resource.MustParse("16Mi"),
						},
					},
					VolumeMounts: []corev1.VolumeMount{archiveHomeMount(true)},
				},
			},
			Volumes: []corev1.Volume{archiveHomeVolume(homeClaimName, true)},
		},
	}
}

func buildArchivePushJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	cfg StorageArchiveConfig,
	target archiveTarget,
) *batchv1.Job {
	backoffLimit := int32(2)
	activeDeadline := archiveJobActiveDeadlineSeconds
	pushTarget := target
	pushTarget.snapshotID = ""

	return &batchv1.Job{
		Name:      archiveJobName(workspace),
		Namespace: workspace.Namespace,
		Labels: map[string]string{
			workspaceManagedByLabel: workspace.Name,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &backoffLimit,
			ActiveDeadlineSeconds: &activeDeadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: archivePodMeta(workspace, ""),
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyOnFailure,
					AutomountServiceAccountToken: boolPointer(false),
					NodeSelector:                 workspace.Spec.NodeSelector,
					Tolerations:                  workspace.Spec.Tolerations,
					Affinity:                     workspace.Spec.Affinity,
					Containers: []corev1.Container{
						{
							Name:      "kopia-archive",
							Image:     cfg.kopiaImage(),
							Command:   []string{"/bin/sh", "-c", archivePushScript},
							Env:       pushTarget.kopiaEnv(),
							Resources: kopiaContainerResources(),
							EnvFrom: []corev1.EnvFromSource{
								{
									SecretRef: &corev1.SecretEnvSource{
										Name: archiveCredsSecretName(workspace),
									},
								},
							},
							VolumeMounts: []corev1.VolumeMount{archiveHomeMount(true)},
						},
					},
					Volumes: []corev1.Volume{archiveHomeVolume(homeClaimName, true)},
				},
			},
		},
	}
}

func injectArchiveRestoreInitContainer(pod *corev1.Pod, plan *archiveRestorePlan) {
	if plan == nil {
		return
	}

	initContainer := corev1.Container{
		Name:      archiveRestoreInitName,
		Image:     plan.kopiaImage,
		Command:   []string{"/bin/sh", "-c", archiveRestoreScript},
		Env:       plan.target.kopiaEnv(),
		Resources: kopiaContainerResources(),
		SecurityContext: &corev1.SecurityContext{
			AllowPrivilegeEscalation: boolPointer(false),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{"ALL"},
			},
		},
		EnvFrom: []corev1.EnvFromSource{
			{
				SecretRef: &corev1.SecretEnvSource{
					Name: plan.secretName,
				},
			},
		},
		VolumeMounts: []corev1.VolumeMount{archiveHomeMount(false)},
	}

	// Prepend before user initializers so restored home files exist first.
	// Note: archive credentials are only referenced via EnvFrom on this
	// initContainer and are never exposed to the main Workspace container.
	pod.Spec.InitContainers = append([]corev1.Container{initContainer}, pod.Spec.InitContainers...)
}
