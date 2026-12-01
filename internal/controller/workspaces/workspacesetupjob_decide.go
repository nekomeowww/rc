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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/envbuilder"
	"github.com/nekomeowww/rc/pkg/envspec"
)

const (
	// SetupJobManagedByLabel identifies Jobs created by the WorkspaceSetupJob controller.
	SetupJobManagedByLabel = "app.kubernetes.io/managed-by"
	// SetupJobManagedByValue is the label value for WorkspaceSetupJob-owned Jobs.
	SetupJobManagedByValue = "rc-workspacesetupjob"
	// SetupJobNameLabel records the owning WorkspaceSetupJob name on the batch/v1 Job.
	SetupJobNameLabel = "workspaces.rc.ayaka.io/setup-job"
	// SetupJobBuildKeyLabel records the short buildKey prefix on the batch/v1 Job.
	SetupJobBuildKeyLabel = "workspaces.rc.ayaka.io/build-key"

	// DefaultBuildKitAddress is the default in-cluster Tier-1 rootless buildkitd address.
	DefaultBuildKitAddress = "tcp://buildkitd.rc-system.svc.cluster.local:1234"
	// DefaultBuildKitNamespace is the default namespace hosting Tier-1 buildkitd Pods.
	DefaultBuildKitNamespace = "rc-system"
	// BuildKitPodAppLabelKey is the label key used to discover Tier-1 buildkitd Pods.
	BuildKitPodAppLabelKey = "app.kubernetes.io/name"
	// BuildKitPodAppLabelValue is the label value for Tier-1 buildkitd Pods.
	BuildKitPodAppLabelValue = "buildkitd"

	// DefaultSetupJobNamespaceLimit is the default max concurrent Building jobs per namespace.
	DefaultSetupJobNamespaceLimit = 2
	// DefaultSetupJobClusterLimit is the default max concurrent Building jobs cluster-wide.
	DefaultSetupJobClusterLimit = 8
	// DefaultUnschedulableSlotReleaseGrace is the grace period before releasing
	// a concurrency slot for an Unschedulable build or buildkitd Pod.
	DefaultUnschedulableSlotReleaseGrace = 2 * time.Minute

	setupJobContainerName          = "envbuilder"
	setupJobTerminationMessagePath = "/dev/termination-log"
	setupJobPushSecretMountDir     = "/var/run/rc/docker"
	setupJobBuildSecretsMountDir   = "/var/run/rc/build-secrets"
	setupJobRegistryCAMountDir     = "/var/run/rc/registry-ca"
	setupJobRegistryCAFileName     = "ca.crt"
	setupJobRegistryCADefaultKey   = "ca.crt"
	setupJobTempDir                = "/tmp"
	setupJobEnvSpecEnvVar          = "RC_ENVSPEC_JSON"
	setupJobUID                    = int64(1000)

	// ReasonSetupJobPending indicates the build is awaiting scheduling/admission.
	ReasonSetupJobPending = "Pending"
	// ReasonSetupJobQueued indicates per-namespace or cluster concurrency limit is full.
	ReasonSetupJobQueued = "ConcurrencyLimitReached"
	// ReasonSetupJobBuilding indicates the build Job is currently running.
	ReasonSetupJobBuilding = "Building"
	// ReasonSetupJobSucceeded indicates the build completed successfully.
	ReasonSetupJobSucceeded = "BuildSucceeded"
	// ReasonSetupJobFailed indicates the build failed.
	ReasonSetupJobFailed = "BuildFailed"
	// ReasonSetupJobCancelled indicates the build was cancelled before completion.
	ReasonSetupJobCancelled = "BuildCancelled"
	// ReasonSetupJobInvalidSpec indicates the EnvSpec JSON or job spec is invalid.
	ReasonSetupJobInvalidSpec = "InvalidEnvSpec"
	// ReasonSetupJobSecretNotFound indicates a referenced Secret does not exist.
	ReasonSetupJobSecretNotFound = "SecretNotFound"
	// ReasonSetupJobSecretNotOptedIn indicates a referenced Secret lacks the opt-in label.
	ReasonSetupJobSecretNotOptedIn = "SecretNotOptedIn"
	// ReasonSetupJobOutOfMemory indicates either the Job Pod or buildkitd Pod was OOMKilled.
	ReasonSetupJobOutOfMemory = "OutOfMemory"
	// ReasonSetupJobDeadlineExceeded indicates the Job exceeded activeDeadlineSeconds.
	ReasonSetupJobDeadlineExceeded = "DeadlineExceeded"
	// ReasonSetupJobSlotReleased indicates the Job's concurrency slot was released due to Unschedulable Pods.
	ReasonSetupJobSlotReleased = "UnschedulableSlotReleased"
)

// SetupJobConcurrencyConfig configures concurrency admission and slot release.
type SetupJobConcurrencyConfig struct {
	MaxPerNamespace          int
	MaxClusterWide           int
	UnschedulableGracePeriod time.Duration
}

// Effective returns cfg with defaults filled for non-positive fields.
func (cfg SetupJobConcurrencyConfig) Effective() SetupJobConcurrencyConfig {
	out := cfg
	if out.MaxPerNamespace <= 0 {
		out.MaxPerNamespace = DefaultSetupJobNamespaceLimit
	}
	if out.MaxClusterWide <= 0 {
		out.MaxClusterWide = DefaultSetupJobClusterLimit
	}
	if out.UnschedulableGracePeriod <= 0 {
		out.UnschedulableGracePeriod = DefaultUnschedulableSlotReleaseGrace
	}

	return out
}

// ComputeSetupJobKeys parses spec.EnvSpecJSON strictly and derives preliminary
// deterministic buildKey and contentHash values.
func ComputeSetupJobKeys(spec workspacesv1alpha1.WorkspaceSetupJobSpec) (*envspec.EnvSpec, string, string, error) {
	parsed, err := envspec.ParseJSON([]byte(spec.EnvSpecJSON))
	if err != nil {
		return nil, "", "", err
	}

	baseSeed := strings.TrimSpace(parsed.Base.Image)
	if baseSeed == "" {
		baseSeed = "preset:" + strings.TrimSpace(parsed.Base.Preset)
	}
	buildKey, err := parsed.BuildKey(baseSeed, envbuilder.BuilderVersion)
	if err != nil {
		return nil, "", "", fmt.Errorf("compute buildKey: %w", err)
	}
	contentHash, err := parsed.ContentHash(buildKey)
	if err != nil {
		return nil, "", "", fmt.Errorf("compute contentHash: %w", err)
	}

	return parsed, buildKey, contentHash, nil
}

// DeriveSetupJobBatchName derives a deterministic DNS-1123 batch/v1 Job name
// from buildKey, setupJobName, and UID so repeated reconciles adopt an
// AlreadyExists Job idempotently without colliding across distinct CRs.
func DeriveSetupJobBatchName(setupJobName string, uid types.UID, buildKey string) string {
	cleanKey := sanitizeDNSFragment(buildKey)
	if len(cleanKey) > 12 {
		cleanKey = cleanKey[:12]
	}
	if cleanKey == "" {
		cleanKey = "job"
	}

	identity := strings.TrimSpace(string(uid))
	if identity == "" {
		identity = strings.TrimSpace(setupJobName)
	}
	sum := sha256.Sum256([]byte(buildKey + "\x00" + identity + "\x00" + setupJobName))
	suffix := hex.EncodeToString(sum[:])[:12]

	return fmt.Sprintf("rc-setup-%s-%s", cleanKey, suffix)
}

func sanitizeDNSFragment(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		}
	}

	return b.String()
}

// ValidateBuildSecretOptIn verifies that every Secret referenced by spec
// (PushSecretRef and BuildSecretRefs) exists in secrets, carries the opt-in
// label rc.ayaka.io/build-secret="true", and contains any required data key.
func ValidateBuildSecretOptIn(
	spec workspacesv1alpha1.WorkspaceSetupJobSpec,
	secrets map[string]*corev1.Secret,
) (string, string) {
	if pushRef := strings.TrimSpace(spec.Output.PushSecretRef); pushRef != "" {
		sec, ok := secrets[pushRef]
		if !ok || sec == nil {
			return ReasonSetupJobSecretNotFound, fmt.Sprintf("Referenced push Secret %q was not found", pushRef)
		}
		if sec.Labels[workspacesv1alpha1.BuildSecretOptInLabel] != workspacesv1alpha1.BuildSecretOptInValue {
			return ReasonSetupJobSecretNotOptedIn, fmt.Sprintf(
				"Push Secret %q must carry opt-in label %s=%q",
				pushRef,
				workspacesv1alpha1.BuildSecretOptInLabel,
				workspacesv1alpha1.BuildSecretOptInValue,
			)
		}
	}

	seenIDs := make(map[string]struct{}, len(spec.BuildSecretRefs))
	for _, ref := range spec.BuildSecretRefs {
		if _, dup := seenIDs[ref.ID]; dup {
			return ReasonSetupJobInvalidSpec, fmt.Sprintf("Duplicate buildSecretRefs id %q", ref.ID)
		}
		seenIDs[ref.ID] = struct{}{}

		sec, ok := secrets[ref.SecretName]
		if !ok || sec == nil {
			return ReasonSetupJobSecretNotFound, fmt.Sprintf("Referenced build Secret %q (id %q) was not found", ref.SecretName, ref.ID)
		}
		if sec.Labels[workspacesv1alpha1.BuildSecretOptInLabel] != workspacesv1alpha1.BuildSecretOptInValue {
			return ReasonSetupJobSecretNotOptedIn, fmt.Sprintf(
				"Build Secret %q (id %q) must carry opt-in label %s=%q",
				ref.SecretName,
				ref.ID,
				workspacesv1alpha1.BuildSecretOptInLabel,
				workspacesv1alpha1.BuildSecretOptInValue,
			)
		}
		if _, hasKey := sec.Data[ref.Key]; !hasKey {
			return ReasonSetupJobInvalidSpec, fmt.Sprintf("Build Secret %q is missing required key %q for id %q", ref.SecretName, ref.Key, ref.ID)
		}
	}

	return "", ""
}

// ReferencedSecretNames returns the deduplicated sorted list of Secret names
// referenced by spec.
func ReferencedSecretNames(spec workspacesv1alpha1.WorkspaceSetupJobSpec) []string {
	set := make(map[string]struct{})
	if pushRef := strings.TrimSpace(spec.Output.PushSecretRef); pushRef != "" {
		set[pushRef] = struct{}{}
	}
	for _, ref := range spec.BuildSecretRefs {
		if name := strings.TrimSpace(ref.SecretName); name != "" {
			set[name] = struct{}{}
		}
	}
	names := make([]string, 0, len(set))
	for name := range set {
		names = append(names, name)
	}
	slices.Sort(names)

	return names
}

// AdmitSetupJob checks per-namespace and cluster-wide concurrency limits.
// Jobs whose SlotReleasedAt is non-nil no longer occupy a concurrency slot.
func AdmitSetupJob(
	current *workspacesv1alpha1.WorkspaceSetupJob,
	allJobs []workspacesv1alpha1.WorkspaceSetupJob,
	cfg SetupJobConcurrencyConfig,
) (bool, string, string) {
	eff := cfg.Effective()

	nsActive := 0
	clusterActive := 0
	for i := range allJobs {
		other := &allJobs[i]
		if other.Namespace == current.Namespace && other.Name == current.Name {
			continue
		}
		if other.Status.Phase != workspacesv1alpha1.WorkspaceSetupJobPhaseBuilding {
			continue
		}
		if other.Status.SlotReleasedAt != nil {
			continue
		}
		clusterActive++
		if other.Namespace == current.Namespace {
			nsActive++
		}
	}

	if nsActive >= eff.MaxPerNamespace {
		return false, ReasonSetupJobQueued, fmt.Sprintf(
			"Namespace %q reached concurrent build limit (%d/%d)",
			current.Namespace,
			nsActive,
			eff.MaxPerNamespace,
		)
	}
	if clusterActive >= eff.MaxClusterWide {
		return false, ReasonSetupJobQueued, fmt.Sprintf(
			"Cluster reached concurrent build limit (%d/%d)",
			clusterActive,
			eff.MaxClusterWide,
		)
	}

	return true, "", ""
}

// ShouldReleaseSlot reports whether a Building job should release its
// concurrency slot because either its build Pod or all observed Tier-1
// buildkitd Pods have remained Unschedulable past the grace period.
func ShouldReleaseSlot(
	job *workspacesv1alpha1.WorkspaceSetupJob,
	jobPods []corev1.Pod,
	buildKitPods []corev1.Pod,
	now time.Time,
	grace time.Duration,
) bool {
	if job == nil ||
		job.Status.Phase != workspacesv1alpha1.WorkspaceSetupJobPhaseBuilding ||
		job.Status.SlotReleasedAt != nil {
		return false
	}
	if grace <= 0 {
		grace = DefaultUnschedulableSlotReleaseGrace
	}

	for i := range jobPods {
		if podUnschedulablePastGrace(&jobPods[i], now, grace) {
			return true
		}
	}

	if len(buildKitPods) > 0 {
		allUnschedulable := true
		for i := range buildKitPods {
			if !podUnschedulablePastGrace(&buildKitPods[i], now, grace) {
				allUnschedulable = false
				break
			}
		}
		if allUnschedulable {
			return true
		}
	}

	return false
}

func podUnschedulablePastGrace(pod *corev1.Pod, now time.Time, grace time.Duration) bool {
	if pod == nil || pod.Status.Phase != corev1.PodPending {
		return false
	}
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodScheduled &&
			cond.Status == corev1.ConditionFalse &&
			cond.Reason == corev1.PodReasonUnschedulable {
			since := cond.LastTransitionTime.Time
			if since.IsZero() {
				since = pod.CreationTimestamp.Time
			}
			if !since.IsZero() && now.Sub(since) >= grace {
				return true
			}
		}
	}

	return false
}

// DetectCrossPodOOM inspects both the build Job Pods and the Tier-1 buildkitd
// Pods for OOMKilled container terminations. For buildkitd Pods, terminations
// that finished strictly before buildStartTime are ignored so historical
// daemon OOMs are not misattributed to later builds.
func DetectCrossPodOOM(
	jobPods []corev1.Pod,
	buildKitPods []corev1.Pod,
	buildStartTime *metav1.Time,
) (bool, string) {
	for i := range jobPods {
		if podHasOOM(&jobPods[i], nil) {
			return true, "job-pod/" + jobPods[i].Name
		}
	}
	for i := range buildKitPods {
		if podHasOOM(&buildKitPods[i], buildStartTime) {
			return true, "buildkitd/" + buildKitPods[i].Name
		}
	}

	return false, ""
}

func podHasOOM(pod *corev1.Pod, notBefore *metav1.Time) bool {
	if pod == nil {
		return false
	}
	check := func(statuses []corev1.ContainerStatus) bool {
		for _, cs := range statuses {
			if terminatedIsOOM(cs.State.Terminated, notBefore) ||
				terminatedIsOOM(cs.LastTerminationState.Terminated, notBefore) {
				return true
			}
		}
		return false
	}

	return check(pod.Status.ContainerStatuses) || check(pod.Status.InitContainerStatuses)
}

func terminatedIsOOM(term *corev1.ContainerStateTerminated, notBefore *metav1.Time) bool {
	if term == nil || term.Reason != "OOMKilled" {
		return false
	}
	if notBefore != nil && !notBefore.IsZero() && !term.FinishedAt.IsZero() {
		if term.FinishedAt.Before(notBefore) {
			return false
		}
	}

	return true
}

// RenderSetupJobInput holds the inputs needed to render a hardened batch/v1 Job
// for a WorkspaceSetupJob.
type RenderSetupJobInput struct {
	SetupJob     *workspacesv1alpha1.WorkspaceSetupJob
	JobName      string
	BuildKey     string
	BuilderImage string
	BuildKitAddr string
}

// RenderSetupJob renders a hardened non-root batch/v1 Job that runs
// `rc-kube envbuild` against the Tier-1 rootless buildkitd daemon.
func RenderSetupJob(in RenderSetupJobInput) *batchv1.Job {
	job := in.SetupJob
	buildKitAddr := strings.TrimSpace(in.BuildKitAddr)
	if buildKitAddr == "" {
		buildKitAddr = DefaultBuildKitAddress
	}

	shortBuildKey := sanitizeDNSFragment(in.BuildKey)
	if len(shortBuildKey) > 63 {
		shortBuildKey = shortBuildKey[:63]
	}

	labels := map[string]string{
		SetupJobManagedByLabel: SetupJobManagedByValue,
		SetupJobNameLabel:      job.Name,
	}
	if shortBuildKey != "" {
		labels[SetupJobBuildKeyLabel] = shortBuildKey
	}

	args := []string{
		"envbuild",
		"--buildkit-addr=" + buildKitAddr,
		"--env-repo=" + job.Spec.Output.EnvRepository,
		"--os=" + string(job.Spec.EffectiveOS()),
		"--arch=" + job.Spec.EffectiveArch(),
		"--lock-mode=" + job.Spec.EffectiveLockMode(),
		"--termination-log=" + setupJobTerminationMessagePath,
		"--cache-scope=" + setupJobCacheScope(job),
	}
	if job.Spec.Output.SetupRepository != "" {
		args = append(args, "--setup-repo="+job.Spec.Output.SetupRepository)
	}
	if job.Spec.Output.CacheRepository != "" {
		args = append(args, "--cache-repo="+job.Spec.Output.CacheRepository)
	}
	if job.Spec.Target.Flatten {
		args = append(args, "--flatten=true")
	}
	if job.Spec.NoCache {
		args = append(args, "--no-cache=true")
	}
	if job.Spec.Output.InsecureRegistry {
		args = append(args, "--insecure-registry=true")
	}

	volumes := []corev1.Volume{
		{
			Name: "tmp",
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
	}
	volumeMounts := []corev1.VolumeMount{
		{
			Name:      "tmp",
			MountPath: setupJobTempDir,
		},
	}

	if pushSecret := strings.TrimSpace(job.Spec.Output.PushSecretRef); pushSecret != "" {
		args = append(args, "--docker-config-dir="+setupJobPushSecretMountDir)
		volumes = append(volumes, corev1.Volume{
			Name: "docker-config",
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName: pushSecret,
					Items: []corev1.KeyToPath{
						{
							Key:  corev1.DockerConfigJsonKey,
							Path: "config.json",
						},
					},
				},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      "docker-config",
			MountPath: setupJobPushSecretMountDir,
			ReadOnly:  true,
		})
	}

	if caRef := job.Spec.Output.RegistryCABundleRef; caRef != nil && strings.TrimSpace(caRef.Name) != "" {
		key := strings.TrimSpace(caRef.Key)
		if key == "" {
			key = setupJobRegistryCADefaultKey
		}
		args = append(args, "--registry-ca-file="+path.Join(setupJobRegistryCAMountDir, setupJobRegistryCAFileName))
		volumes = append(volumes, corev1.Volume{
			Name: "registry-ca",
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: caRef.Name,
					},
					Items: []corev1.KeyToPath{
						{
							Key:  key,
							Path: setupJobRegistryCAFileName,
						},
					},
				},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      "registry-ca",
			MountPath: setupJobRegistryCAMountDir,
			ReadOnly:  true,
		})
	}

	if len(job.Spec.BuildSecretRefs) > 0 {
		args = append(args, "--build-secrets-dir="+setupJobBuildSecretsMountDir)
		projections := make([]corev1.VolumeProjection, 0, len(job.Spec.BuildSecretRefs))
		for _, ref := range job.Spec.BuildSecretRefs {
			projections = append(projections, corev1.VolumeProjection{
				Secret: &corev1.SecretProjection{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: ref.SecretName,
					},
					Items: []corev1.KeyToPath{
						{
							Key:  ref.Key,
							Path: ref.ID,
						},
					},
				},
			})
		}
		volumes = append(volumes, corev1.Volume{
			Name: "build-secrets",
			VolumeSource: corev1.VolumeSource{
				Projected: &corev1.ProjectedVolumeSource{
					Sources: projections,
				},
			},
		})
		volumeMounts = append(volumeMounts, corev1.VolumeMount{
			Name:      "build-secrets",
			MountPath: setupJobBuildSecretsMountDir,
			ReadOnly:  true,
		})
	}

	podLabels := make(map[string]string, len(labels))
	maps.Copy(podLabels, labels)

	return &batchv1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      in.JobName,
			Namespace: job.Namespace,
			Labels:    labels,
		},
		Spec: batchv1.JobSpec{
			BackoffLimit:            ptr.To(int32(0)),
			ActiveDeadlineSeconds:   ptr.To(job.Spec.EffectiveActiveDeadlineSeconds()),
			TTLSecondsAfterFinished: ptr.To(job.Spec.EffectiveTTLSecondsAfterFinished()),
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: podLabels,
				},
				Spec: corev1.PodSpec{
					RestartPolicy:                corev1.RestartPolicyNever,
					AutomountServiceAccountToken: ptr.To(false),
					SecurityContext: &corev1.PodSecurityContext{
						RunAsNonRoot: ptr.To(true),
						RunAsUser:    ptr.To(setupJobUID),
						RunAsGroup:   ptr.To(setupJobUID),
						FSGroup:      ptr.To(setupJobUID),
						SeccompProfile: &corev1.SeccompProfile{
							Type: corev1.SeccompProfileTypeRuntimeDefault,
						},
					},
					Containers: []corev1.Container{
						{
							Name:                     setupJobContainerName,
							Image:                    in.BuilderImage,
							Command:                  []string{"rc-kube"},
							Args:                     args,
							TerminationMessagePath:   setupJobTerminationMessagePath,
							TerminationMessagePolicy: corev1.TerminationMessageReadFile,
							Env: []corev1.EnvVar{
								{
									Name:  setupJobEnvSpecEnvVar,
									Value: job.Spec.EnvSpecJSON,
								},
								{
									Name:  "HOME",
									Value: setupJobTempDir,
								},
								{
									Name:  "TMPDIR",
									Value: setupJobTempDir,
								},
							},
							SecurityContext: &corev1.SecurityContext{
								RunAsNonRoot:             ptr.To(true),
								RunAsUser:                ptr.To(setupJobUID),
								ReadOnlyRootFilesystem:   ptr.To(true),
								AllowPrivilegeEscalation: ptr.To(false),
								Capabilities: &corev1.Capabilities{
									Drop: []corev1.Capability{
										"ALL",
									},
								},
							},
							VolumeMounts: volumeMounts,
						},
					},
					Volumes: volumes,
				},
			},
		},
	}
}

// DecodeBuildResultFromPods extracts and decodes the structured BuildResult
// JSON written to /dev/termination-log by the envbuilder container.
func DecodeBuildResultFromPods(pods []corev1.Pod) (*envbuilder.BuildResult, error) {
	for i := range pods {
		for _, cs := range pods[i].Status.ContainerStatuses {
			if cs.Name != setupJobContainerName {
				continue
			}
			var raw string
			if cs.State.Terminated != nil && strings.TrimSpace(cs.State.Terminated.Message) != "" {
				raw = cs.State.Terminated.Message
			} else if cs.LastTerminationState.Terminated != nil && strings.TrimSpace(cs.LastTerminationState.Terminated.Message) != "" {
				raw = cs.LastTerminationState.Terminated.Message
			}
			if raw == "" {
				continue
			}
			var res envbuilder.BuildResult
			if err := json.Unmarshal([]byte(raw), &res); err != nil {
				return nil, fmt.Errorf("decode build termination log from pod %s: %w", pods[i].Name, err)
			}

			return &res, nil
		}
	}

	return nil, nil
}

// ApplyBuildResultToStatus projects a decoded BuildResult onto
// WorkspaceSetupJobStatus while respecting all CRD schema bounds.
func ApplyBuildResultToStatus(status *workspacesv1alpha1.WorkspaceSetupJobStatus, res *envbuilder.BuildResult) {
	if status == nil || res == nil {
		return
	}

	if res.ResolvedEnv != nil {
		if res.ResolvedEnv.BuildKey != "" {
			status.BuildKey = truncateString(res.ResolvedEnv.BuildKey, 128)
		}
		if res.ResolvedEnv.ContentHash != "" {
			status.ContentHash = truncateString(res.ResolvedEnv.ContentHash, 128)
		}
		resolved := &workspacesv1alpha1.WorkspaceSetupJobResolvedEnv{
			Image:     truncateString(res.ResolvedEnv.Image, 512),
			Flattened: res.ResolvedEnv.Flattened,
		}
		for i, ov := range res.ResolvedEnv.Overlays {
			if i >= 32 {
				break
			}
			entry := workspacesv1alpha1.WorkspaceSetupJobResolvedOverlay{
				Name:      truncateString(ov.Name, 63),
				Image:     truncateString(ov.Image, 512),
				MountPath: truncateString(ov.MountPath, 256),
				SubPath:   truncateString(ov.SubPath, 256),
				Default:   ov.Default,
			}
			if ov.Activation != nil {
				act := &workspacesv1alpha1.WorkspaceSetupActivation{
					JupyterPath:   truncateString(ov.Activation.JupyterPath, 256),
					ShellHookPath: truncateString(ov.Activation.ShellHookPath, 256),
				}
				for j, p := range ov.Activation.PathPrepend {
					if j >= 32 {
						break
					}
					act.PathPrepend = append(act.PathPrepend, truncateString(p, 256))
				}
				if len(ov.Activation.Env) > 0 {
					act.Env = make(map[string]string, min(len(ov.Activation.Env), 128))
					keys := make([]string, 0, len(ov.Activation.Env))
					for k := range ov.Activation.Env {
						keys = append(keys, k)
					}
					slices.Sort(keys)
					for j, k := range keys {
						if j >= 128 {
							break
						}
						act.Env[truncateString(k, 128)] = truncateString(ov.Activation.Env[k], 4096)
					}
				}
				entry.Activation = act
			}
			resolved.Overlays = append(resolved.Overlays, entry)
		}
		status.ResolvedEnv = resolved
	}

	omitted := res.OmittedSteps
	steps := res.Steps
	if len(steps) > workspacesv1alpha1.MaxSetupJobSteps {
		omitted += len(steps) - workspacesv1alpha1.MaxSetupJobSteps
		steps = steps[len(steps)-workspacesv1alpha1.MaxSetupJobSteps:]
	}
	status.OmittedSteps = omitted
	if len(steps) > 0 {
		status.Steps = make([]workspacesv1alpha1.WorkspaceSetupJobStep, 0, len(steps))
		for _, s := range steps {
			status.Steps = append(status.Steps, workspacesv1alpha1.WorkspaceSetupJobStep{
				Name:       truncateString(s.Name, 256),
				Status:     truncateString(s.Status, 32),
				Cached:     s.Cached,
				DurationMs: s.DurationMs,
				Error:      truncateString(s.Error, 512),
			})
		}
	}

	if res.FailedStep != nil {
		status.FailedStep = &workspacesv1alpha1.WorkspaceSetupJobFailedStep{
			Name:    truncateString(res.FailedStep.Name, 256),
			Error:   truncateString(res.FailedStep.Error, 512),
			LogTail: truncateString(res.FailedStep.LogTail, 2048),
		}
	}

	status.CacheStats = workspacesv1alpha1.WorkspaceSetupJobCacheStats{
		RegistryHeadHit: res.CacheStats.RegistryHeadHit,
		CachedSteps:     res.CacheStats.CachedSteps,
		TotalSteps:      res.CacheStats.TotalSteps,
	}

	if len(res.PhaseDurations) > 0 {
		status.PhaseDurations = make(map[string]int64, min(len(res.PhaseDurations), 32))
		keys := make([]string, 0, len(res.PhaseDurations))
		for k := range res.PhaseDurations {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for i, k := range keys {
			if i >= 32 {
				break
			}
			status.PhaseDurations[k] = res.PhaseDurations[k]
		}
	}
}

// BuildPublishedWorkspaceSetup computes the desired WorkspaceSetup CR for a
// resolved overlay when spec.publishSetups is true. When an existing CR has a
// different image digest, revision is incremented by 1.
func BuildPublishedWorkspaceSetup(
	job *workspacesv1alpha1.WorkspaceSetupJob,
	overlay workspacesv1alpha1.WorkspaceSetupJobResolvedOverlay,
	existing *workspacesv1alpha1.WorkspaceSetup,
) *workspacesv1alpha1.WorkspaceSetup {
	revision := int64(1)
	if existing != nil {
		revision = existing.Spec.EffectiveRevision()
		if existing.Spec.Image != overlay.Image {
			revision++
		}
	}

	mountPath := overlay.MountPath
	if mountPath == "" {
		mountPath = workspacesv1alpha1.DefaultWorkspaceSetupMountPath(overlay.Name)
	}
	mountPath = path.Clean(mountPath)

	desired := &workspacesv1alpha1.WorkspaceSetup{
		ObjectMeta: metav1.ObjectMeta{
			Name:      overlay.Name,
			Namespace: job.Namespace,
			Labels: map[string]string{
				SetupJobManagedByLabel: SetupJobManagedByValue,
				SetupJobNameLabel:      job.Name,
			},
		},
		Spec: workspacesv1alpha1.WorkspaceSetupSpec{
			Image:    overlay.Image,
			Revision: revision,
			Platform: workspacesv1alpha1.WorkspaceSetupPlatform{
				OS:   job.Spec.EffectiveOS(),
				Arch: job.Spec.EffectiveArch(),
			},
			MountPath:  mountPath,
			SubPath:    overlay.SubPath,
			Activation: overlay.Activation.DeepCopy(),
		},
	}

	return desired
}

func truncateString(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}

	return s[:maxLen-3] + "..."
}

// setupJobCacheScope returns the scope that keeps a build's artifacts and
// caches apart from other scopes: spec.cacheScope, or the namespace, which is
// the narrowest boundary rc knows on its own.
func setupJobCacheScope(job *workspacesv1alpha1.WorkspaceSetupJob) string {
	if scope := strings.TrimSpace(job.Spec.CacheScope); scope != "" {
		return scope
	}

	return "namespace/" + job.Namespace
}
