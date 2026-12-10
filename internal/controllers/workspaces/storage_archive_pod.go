package workspaces

import (
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const (
	archiveJobActiveDeadlineSeconds = int64(1800)

	archivePushScript = `set -eu
set -- --override-hostname=workspace --override-username=rc --no-check-for-updates \
  --bucket="$ARCHIVE_BUCKET" --region="$ARCHIVE_REGION" --prefix="$ARCHIVE_PREFIX"
if [ -n "${ARCHIVE_ENDPOINT:-}" ]; then
  set -- "$@" --endpoint="$ARCHIVE_ENDPOINT"
fi
if [ "${ARCHIVE_DISABLE_TLS:-}" = "true" ]; then
  set -- "$@" --disable-tls
fi
kopia repository connect s3 "$@" || kopia repository create s3 "$@"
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

	archiveRestoreScript = `set -eu
if [ -f "$ARCHIVE_RESTORE_MARKER" ]; then
  exit 0
fi
set -- --override-hostname=workspace --override-username=rc --no-check-for-updates \
  --bucket="$ARCHIVE_BUCKET" --region="$ARCHIVE_REGION" --prefix="$ARCHIVE_PREFIX"
if [ -n "${ARCHIVE_ENDPOINT:-}" ]; then
  set -- "$@" --endpoint="$ARCHIVE_ENDPOINT"
fi
if [ "${ARCHIVE_DISABLE_TLS:-}" = "true" ]; then
  set -- "$@" --disable-tls
fi
kopia repository connect s3 "$@"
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

func normalizeArchiveEndpoint(endpoint string, disableTLS bool) (host string, tlsDisabled bool) {
	tlsDisabled = disableTLS
	if endpoint == "" {
		return "", tlsDisabled
	}

	ep := endpoint
	if strings.HasPrefix(ep, "http://") {
		ep = strings.TrimPrefix(ep, "http://")
		tlsDisabled = true
	} else {
		ep = strings.TrimPrefix(ep, "https://")
	}

	return strings.TrimRight(ep, "/"), tlsDisabled
}

func kopiaTargetEnv(bucket, region, prefix, endpoint string, disableTLS bool, snapshotID string) []corev1.EnvVar {
	host, tlsDisabled := normalizeArchiveEndpoint(endpoint, disableTLS)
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
			Value: bucket,
		},
		{
			Name:  "ARCHIVE_REGION",
			Value: region,
		},
		{
			Name:  "ARCHIVE_PREFIX",
			Value: prefix + "/",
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
			Value: "true",
		})
	}
	if snapshotID != "" {
		env = append(env, corev1.EnvVar{
			Name:  "ARCHIVE_SNAPSHOT_ID",
			Value: snapshotID,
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

func buildArchiveHoldPod(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	cfg StorageArchiveConfig,
) *corev1.Pod {
	gracePeriod := int64(0)

	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      archiveHoldPodName(workspace),
			Namespace: workspace.Namespace,
			Labels: map[string]string{
				workspaceManagedByLabel: workspace.Name,
			},
			Annotations: map[string]string{
				karpenterDoNotDisruptKey: "true",
			},
		},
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
					VolumeMounts: []corev1.VolumeMount{
						{
							Name:      archiveHomeVolumeName,
							MountPath: archiveHomeMountPath,
							ReadOnly:  true,
						},
					},
				},
			},
			Volumes: []corev1.Volume{
				{
					Name: archiveHomeVolumeName,
					VolumeSource: corev1.VolumeSource{
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
							ClaimName: homeClaimName,
							ReadOnly:  true,
						},
					},
				},
			},
		},
	}
}

func buildArchivePushJob(
	workspace *workspacesv1alpha1.Workspace,
	homeClaimName string,
	cfg StorageArchiveConfig,
	bucket, region, prefix string,
) *batchv1.Job {
	backoffLimit := int32(2)
	activeDeadline := archiveJobActiveDeadlineSeconds

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      archiveJobName(workspace),
			Namespace: workspace.Namespace,
			Labels: map[string]string{
				workspaceManagedByLabel: workspace.Name,
			},
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:          &backoffLimit,
			ActiveDeadlineSeconds: &activeDeadline,
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						workspaceManagedByLabel: workspace.Name,
					},
					Annotations: map[string]string{
						karpenterDoNotDisruptKey: "true",
					},
				},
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
							Env:       kopiaTargetEnv(bucket, region, prefix, cfg.Endpoint, cfg.DisableTLS, ""),
							Resources: kopiaContainerResources(),
							EnvFrom: []corev1.EnvFromSource{
								{
									SecretRef: &corev1.SecretEnvSource{
										LocalObjectReference: corev1.LocalObjectReference{
											Name: archiveCredsSecretName(workspace),
										},
									},
								},
							},
							VolumeMounts: []corev1.VolumeMount{
								{
									Name:      archiveHomeVolumeName,
									MountPath: archiveHomeMountPath,
									ReadOnly:  true,
								},
							},
						},
					},
					Volumes: []corev1.Volume{
						{
							Name: archiveHomeVolumeName,
							VolumeSource: corev1.VolumeSource{
								PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
									ClaimName: homeClaimName,
									ReadOnly:  true,
								},
							},
						},
					},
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
		Env:       kopiaTargetEnv(plan.bucket, plan.region, plan.prefix, plan.endpoint, plan.disableTLS, plan.snapshotID),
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
					LocalObjectReference: corev1.LocalObjectReference{
						Name: plan.secretName,
					},
				},
			},
		},
		VolumeMounts: []corev1.VolumeMount{
			{
				Name:      archiveHomeVolumeName,
				MountPath: archiveHomeMountPath,
			},
		},
	}

	// Prepend before user initializers so restored home files exist first.
	// Note: archive credentials are only referenced via EnvFrom on this
	// initContainer and are never exposed to the main Workspace container.
	pod.Spec.InitContainers = append([]corev1.Container{initContainer}, pod.Spec.InitContainers...)
}
