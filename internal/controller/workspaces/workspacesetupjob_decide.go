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

	"github.com/nekomeowww/rc/envbuild/pkg/report"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	envbuilder "github.com/nekomeowww/rc/envbuild/pkg/builder"
	"github.com/nekomeowww/rc/envbuild/pkg/envspec"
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

	// DefaultSetupJobNamespaceLimit is the default max concurrent Building jobs per namespace.
	DefaultSetupJobNamespaceLimit = 2
	// DefaultSetupJobClusterLimit is the default max concurrent Building jobs cluster-wide.
	DefaultSetupJobClusterLimit = 8
	// DefaultUnschedulableSlotReleaseGrace is the grace period before releasing
	// a concurrency slot for an Unschedulable build Pod.
	DefaultUnschedulableSlotReleaseGrace = 2 * time.Minute

	// setupJobContainerName is the publish stage, the only stage that writes
	// the termination log.
	setupJobContainerName          = "setup-publish"
	setupJobPrepareContainerName   = "setup-prepare"
	setupJobRunContainerName       = "setup-run"
	setupJobTerminationMessagePath = "/dev/termination-log"
	setupJobPushSecretMountDir     = "/var/run/rc/docker"
	setupJobBuildSecretsMountDir   = "/var/run/rc/build-secrets"
	setupJobRegistryCAMountDir     = "/var/run/rc/registry-ca"
	setupJobRegistryCAFileName     = "ca.crt"
	setupJobRegistryCADefaultKey   = "ca.crt"
	setupJobWorkDir                = "/var/run/rc/setup"
	// The stages share two volumes under setupJobWorkDir. prepared is
	// written by setup-prepare and read-only everywhere else; output is
	// written by setup-run, which runs user code as root, and read-only in
	// publish. publish trusts prepared, so setup-run must never write it.
	setupJobPreparedVolumeName     = "setup-prepared"
	setupJobPreparedDir            = setupJobWorkDir + "/prepared"
	setupJobOutputVolumeName       = "setup-output"
	setupJobOutputDir              = setupJobWorkDir + "/output"
	setupJobTempDir                = "/tmp"
	setupJobTempVolumeName         = "tmp"
	setupJobEnvSpecMountDir        = "/var/run/rc/envspec"
	setupJobEnvSpecVolumeName      = "envspec"
	setupJobEnvSpecConfigMapSuffix = "-envspec"
	// setupJobEnvBuildExecutable is envbuild in the envbuild image.
	setupJobEnvBuildExecutable = "/usr/local/bin/envbuild"
	// setupJobEnvBuildDir is the emptyDir envbuild-install copies envbuild
	// into for setup-run.
	setupJobEnvBuildDir                  = "/opt/rc/envbuild"
	setupJobEnvBuildVolumeName           = "envbuild-bin"
	setupJobEnvBuildInstallContainerName = "envbuild-install"
	setupJobUID                          = int64(1000)
	setupJobRootID                       = int64(0)

	// setupJobEnvSpecKey is both the ConfigMap data key and the mounted file name.
	setupJobEnvSpecKey = "envspec.json"
	// setupJobObjectNameMaxLength is the DNS-1123 subdomain limit that
	// ConfigMap names must satisfy.
	setupJobObjectNameMaxLength = 253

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
	// ReasonSetupJobOutOfMemory indicates the build Job Pod was OOMKilled.
	ReasonSetupJobOutOfMemory = "OutOfMemory"
	// ReasonSetupJobDeadlineExceeded indicates the Job exceeded activeDeadlineSeconds.
	ReasonSetupJobDeadlineExceeded = "DeadlineExceeded"
	// ReasonSetupJobSlotReleased indicates the Job's concurrency slot was released due to Unschedulable Pods.
	ReasonSetupJobSlotReleased = "UnschedulableSlotReleased"
	// ReasonSetupJobRuntimeClassRequired indicates the controller has no
	// sandboxing RuntimeClass for root setups and the default runtime is not allowed.
	ReasonSetupJobRuntimeClassRequired = "SetupRuntimeClassRequired"
	// ReasonSetupJobPublishConflict indicates publishSetups found a
	// WorkspaceSetup with an overlay's name that it does not manage.
	ReasonSetupJobPublishConflict = "PublishConflict"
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
	buildKey, err := parsed.BuildKey(baseSeed, envbuilder.Version)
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
// concurrency slot because its build Pod has remained Unschedulable past the
// grace period.
func ShouldReleaseSlot(
	job *workspacesv1alpha1.WorkspaceSetupJob,
	jobPods []corev1.Pod,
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

// DetectJobPodOOM inspects the build Job Pods for OOMKilled container
// terminations and names the Pod that was killed.
func DetectJobPodOOM(jobPods []corev1.Pod) (bool, string) {
	for i := range jobPods {
		if podHasOOM(&jobPods[i]) {
			return true, "job-pod/" + jobPods[i].Name
		}
	}

	return false, ""
}

func podHasOOM(pod *corev1.Pod) bool {
	if pod == nil {
		return false
	}
	check := func(statuses []corev1.ContainerStatus) bool {
		for _, cs := range statuses {
			if terminatedIsOOM(cs.State.Terminated) ||
				terminatedIsOOM(cs.LastTerminationState.Terminated) {
				return true
			}
		}
		return false
	}

	return check(pod.Status.ContainerStatuses) || check(pod.Status.InitContainerStatuses)
}

func terminatedIsOOM(term *corev1.ContainerStateTerminated) bool {
	return term != nil && term.Reason == "OOMKilled"
}

// SetupJobEnvSpecConfigMapName derives the name of the ConfigMap that carries
// the EnvSpec JSON for the batch/v1 Job named jobName.
func SetupJobEnvSpecConfigMapName(jobName string) string {
	prefix := jobName
	if maxPrefix := setupJobObjectNameMaxLength - len(setupJobEnvSpecConfigMapSuffix); len(prefix) > maxPrefix {
		prefix = strings.TrimRight(prefix[:maxPrefix], "-.")
	}

	return prefix + setupJobEnvSpecConfigMapSuffix
}

// setupJobLabels returns the labels shared by the batch/v1 Job, its Pod, and
// its EnvSpec ConfigMap.
func setupJobLabels(job *workspacesv1alpha1.WorkspaceSetupJob, buildKey string) map[string]string {
	labels := map[string]string{
		SetupJobManagedByLabel: SetupJobManagedByValue,
		SetupJobNameLabel:      job.Name,
	}
	shortBuildKey := sanitizeDNSFragment(buildKey)
	if len(shortBuildKey) > 63 {
		shortBuildKey = shortBuildKey[:63]
	}
	if shortBuildKey != "" {
		labels[SetupJobBuildKeyLabel] = shortBuildKey
	}

	return labels
}

// RenderSetupJobEnvSpecConfigMap renders the ConfigMap that delivers
// spec.envSpecJSON to every build stage as a file. Inline overlay files make
// the spec too large for one environment variable string, which Linux caps at
// 128 KiB (MAX_ARG_STRLEN).
func RenderSetupJobEnvSpecConfigMap(
	job *workspacesv1alpha1.WorkspaceSetupJob,
	jobName string,
	buildKey string,
) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      SetupJobEnvSpecConfigMapName(jobName),
			Namespace: job.Namespace,
			Labels:    setupJobLabels(job, buildKey),
		},
		Data: map[string]string{
			setupJobEnvSpecKey: job.Spec.EnvSpecJSON,
		},
	}
}

// RenderSetupJobInput holds the inputs needed to render the batch/v1 Job
// for a WorkspaceSetupJob.
type RenderSetupJobInput struct {
	SetupJob *workspacesv1alpha1.WorkspaceSetupJob
	JobName  string
	BuildKey string
	// EnvBuildImage provides the rc-kube that the init container injects.
	EnvBuildImage string
	// BaseImage is the EnvSpec base image the setup runs in.
	BaseImage string
	// Platform is the EnvSpec platform; the setup runs on a node of it.
	Platform envspec.PlatformSpec
	// RuntimeClassName sandboxes the root setup. Empty selects the cluster
	// default runtime, which only development clusters should allow.
	RuntimeClassName string
}

// RenderSetupJob renders the batch/v1 Job that builds an EnvSpec in three
// stages sharing one work directory, so the setup code never sees registry
// credentials:
//
//   - envbuild-install (init, envbuild image) copies envbuild into an
//     emptyDir for setup-run, whose base image has no envbuild.
//   - setup-prepare (init, envbuild image, non-root) resolves the EnvSpec and
//     reads the registry with the push credentials.
//   - setup-run (init, EnvSpec base image, root) runs the setup in place in the
//     base image's own root filesystem and captures the changes as one layer.
//     Only build secrets are mounted; the RuntimeClass is the isolation boundary.
//   - setup-publish (main, envbuild image, non-root) pushes base plus layer
//     and writes the BuildResult termination log.
//
// Each stage exits 0 and passes errors forward through the work directory, so
// only the publish stage decides the Pod's result.
func RenderSetupJob(in RenderSetupJobInput) (*batchv1.Job, error) {
	job := in.SetupJob
	baseImage := strings.TrimSpace(in.BaseImage)
	if baseImage == "" {
		return nil, fmt.Errorf("render setup Job %s/%s: base image is required", job.Namespace, job.Name)
	}
	if in.Platform.OS == "" || in.Platform.Arch == "" {
		return nil, fmt.Errorf("render setup Job %s/%s: EnvSpec platform is required", job.Namespace, job.Name)
	}
	envBuildImage := strings.TrimSpace(in.EnvBuildImage)
	if envBuildImage == "" {
		return nil, fmt.Errorf("render setup Job %s/%s: envbuild image is required", job.Namespace, job.Name)
	}
	install, envBuildVolume, envBuildMount := envBuildInjection(envBuildImage)

	labels := setupJobLabels(job, in.BuildKey)

	workDirArg := "--work-dir=" + setupJobWorkDir
	specFileArg := "--spec-file=" + path.Join(setupJobEnvSpecMountDir, setupJobEnvSpecKey)
	prepareArgs := []string{
		"prepare",
		workDirArg,
		specFileArg,
		"--env-repo=" + job.Spec.Output.EnvRepository,
	}
	if setupRepo := strings.TrimSpace(job.Spec.Output.SetupRepository); setupRepo != "" {
		prepareArgs = append(prepareArgs, "--setup-repo="+setupRepo)
	}
	prepareArgs = append(
		prepareArgs,
		"--lock-mode="+job.Spec.EffectiveLockMode(),
		"--cache-scope="+setupJobCacheScope(job),
	)
	if job.Spec.NoCache {
		prepareArgs = append(prepareArgs, "--no-cache=true")
	}
	runArgs := []string{
		"run",
		workDirArg,
		specFileArg,
	}

	preparedMount := func(readOnly bool) corev1.VolumeMount {
		return corev1.VolumeMount{
			Name:      setupJobPreparedVolumeName,
			MountPath: setupJobPreparedDir,
			ReadOnly:  readOnly,
		}
	}
	outputMount := func(readOnly bool) corev1.VolumeMount {
		return corev1.VolumeMount{
			Name:      setupJobOutputVolumeName,
			MountPath: setupJobOutputDir,
			ReadOnly:  readOnly,
		}
	}
	tempMount := corev1.VolumeMount{
		Name:      setupJobTempVolumeName,
		MountPath: setupJobTempDir,
	}
	envSpecMount := corev1.VolumeMount{
		Name:      setupJobEnvSpecVolumeName,
		MountPath: setupJobEnvSpecMountDir,
		ReadOnly:  true,
	}
	volumes := []corev1.Volume{
		envBuildVolume,
		{
			Name: setupJobPreparedVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
		{
			Name: setupJobOutputVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
		{
			Name: setupJobTempVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
		{
			Name: setupJobEnvSpecVolumeName,
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{
						Name: SetupJobEnvSpecConfigMapName(in.JobName),
					},
					Items: []corev1.KeyToPath{
						{
							Key:  setupJobEnvSpecKey,
							Path: setupJobEnvSpecKey,
						},
					},
				},
			},
		},
	}
	// registryMounts go to the prepare and publish stages only, never to the
	// root setup stage.
	var registryArgs []string
	var registryMounts []corev1.VolumeMount
	runMounts := []corev1.VolumeMount{
		envBuildMount,
		preparedMount(true),
		outputMount(false),
		envSpecMount,
	}

	if job.Spec.Output.InsecureRegistry {
		registryArgs = append(registryArgs, "--insecure-registry=true")
	}

	var imagePullSecrets []corev1.LocalObjectReference
	if pushSecret := strings.TrimSpace(job.Spec.Output.PushSecretRef); pushSecret != "" {
		// Base images often live in the same private registry the build pushes to.
		// NOTICE: Only the kubelet reads imagePullSecrets to pull images; they are
		// not mounted into any container, so setup-run still holds no registry
		// credentials. The docker-config volume below goes to registryMounts only.
		imagePullSecrets = append(imagePullSecrets, corev1.LocalObjectReference{
			Name: pushSecret,
		})
		registryArgs = append(registryArgs, "--docker-config-dir="+setupJobPushSecretMountDir)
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
		registryMounts = append(registryMounts, corev1.VolumeMount{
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
		registryArgs = append(registryArgs, "--registry-ca-file="+path.Join(setupJobRegistryCAMountDir, setupJobRegistryCAFileName))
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
		registryMounts = append(registryMounts, corev1.VolumeMount{
			Name:      "registry-ca",
			MountPath: setupJobRegistryCAMountDir,
			ReadOnly:  true,
		})
	}

	if len(job.Spec.BuildSecretRefs) > 0 {
		runArgs = append(runArgs, "--build-secrets-dir="+setupJobBuildSecretsMountDir)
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
		runMounts = append(runMounts, corev1.VolumeMount{
			Name:      "build-secrets",
			MountPath: setupJobBuildSecretsMountDir,
			ReadOnly:  true,
		})
	}

	prepareArgs = append(prepareArgs, registryArgs...)
	publishArgs := append([]string{
		"publish",
		workDirArg,
		specFileArg,
		"--env-repo=" + job.Spec.Output.EnvRepository,
		"--termination-log=" + setupJobTerminationMessagePath,
	}, registryArgs...)
	prepareMounts := append([]corev1.VolumeMount{
		preparedMount(false),
		tempMount,
		envSpecMount,
	}, registryMounts...)
	publishMounts := append([]corev1.VolumeMount{
		preparedMount(true),
		outputMount(true),
		tempMount,
		envSpecMount,
	}, registryMounts...)

	podLabels := make(map[string]string, len(labels))
	maps.Copy(podLabels, labels)

	var runtimeClassName *string
	if name := strings.TrimSpace(in.RuntimeClassName); name != "" {
		runtimeClassName = ptr.To(name)
	}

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
					// NOTICE: No service account token. No stage needs the Kubernetes
					// API: the EnvSpec arrives from a ConfigMap volume and the result
					// leaves through the termination log, so root setup code gets no
					// credential to act as the namespace's service account.
					RestartPolicy:                corev1.RestartPolicyNever,
					AutomountServiceAccountToken: ptr.To(false),
					RuntimeClassName:             runtimeClassName,
					// The captured layer is appended to the base image of the
					// EnvSpec platform, so the setup runs on a node of it.
					NodeSelector: map[string]string{
						corev1.LabelOSStable:   in.Platform.OS.String(),
						corev1.LabelArchStable: in.Platform.Arch.String(),
					},
					ImagePullSecrets: imagePullSecrets,
					// The setup-run stage runs as root, so users are set per
					// container instead of on the Pod.
					SecurityContext: &corev1.PodSecurityContext{
						SeccompProfile: &corev1.SeccompProfile{
							Type: corev1.SeccompProfileTypeRuntimeDefault,
						},
					},
					// NOTICE: With RestartPolicyNever a failing init container fails
					// the Pod and the main container never starts, so a stage that
					// exited non-zero would leave no BuildResult termination log
					// (DecodeBuildResultFromPods reads setup-publish only). prepare
					// and run record failures in the work dir and exit 0 instead.
					// Reference: runEnvBuildPrepare and runEnvBuildRun in
					// `envbuild/internal/cli/cli.go`.
					InitContainers: []corev1.Container{
						install,
						{
							Name:    setupJobPrepareContainerName,
							Image:   in.EnvBuildImage,
							Command: []string{setupJobEnvBuildExecutable},
							Args:    prepareArgs,
							Env: []corev1.EnvVar{
								{
									Name:  "HOME",
									Value: setupJobTempDir,
								},
								{
									Name:  "TMPDIR",
									Value: setupJobTempDir,
								},
							},
							SecurityContext: setupJobNonRootSecurityContext(),
							VolumeMounts:    prepareMounts,
						},
						{
							Name:  setupJobRunContainerName,
							Image: baseImage,
							// prepare resolves a tag to its current digest and
							// publish appends to that digest, so a stale cached
							// tag on the node must not run the setup.
							ImagePullPolicy: baseImagePullPolicy(baseImage),
							Command:         []string{path.Join(setupJobEnvBuildDir, "envbuild")},
							Args:            runArgs,
							// The setup installs packages into the base image's own
							// root filesystem, so it runs as root. The RuntimeClass
							// sandbox, not the user ID, isolates it from the node.
							SecurityContext: &corev1.SecurityContext{
								RunAsUser:                ptr.To(setupJobRootID),
								RunAsGroup:               ptr.To(setupJobRootID),
								ReadOnlyRootFilesystem:   ptr.To(false),
								AllowPrivilegeEscalation: ptr.To(true),
							},
							VolumeMounts: runMounts,
						},
					},
					Containers: []corev1.Container{
						{
							Name:                     setupJobContainerName,
							Image:                    in.EnvBuildImage,
							Command:                  []string{setupJobEnvBuildExecutable},
							Args:                     publishArgs,
							TerminationMessagePath:   setupJobTerminationMessagePath,
							TerminationMessagePolicy: corev1.TerminationMessageReadFile,
							Env: []corev1.EnvVar{
								{
									Name:  "HOME",
									Value: setupJobTempDir,
								},
								{
									Name:  "TMPDIR",
									Value: setupJobTempDir,
								},
							},
							SecurityContext: setupJobNonRootSecurityContext(),
							VolumeMounts:    publishMounts,
						},
					},
					Volumes: volumes,
				},
			},
		},
	}, nil
}

// setupJobNonRootSecurityContext hardens the stages that hold registry
// credentials.
func setupJobNonRootSecurityContext() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		RunAsNonRoot:             ptr.To(true),
		RunAsUser:                ptr.To(setupJobUID),
		RunAsGroup:               ptr.To(setupJobUID),
		ReadOnlyRootFilesystem:   ptr.To(true),
		AllowPrivilegeEscalation: ptr.To(false),
		Capabilities: &corev1.Capabilities{
			Drop: []corev1.Capability{
				"ALL",
			},
		},
	}
}

// envBuildInjection returns the init container that copies envbuild into an
// emptyDir, the emptyDir, and its read-only mount for setup-run, which runs
// in the user's base image.
func envBuildInjection(image string) (corev1.Container, corev1.Volume, corev1.VolumeMount) {
	install := corev1.Container{
		Name:    setupJobEnvBuildInstallContainerName,
		Image:   image,
		Command: []string{setupJobEnvBuildExecutable},
		Args: []string{
			"install",
			setupJobEnvBuildDir,
		},
		VolumeMounts: []corev1.VolumeMount{
			{
				Name:      setupJobEnvBuildVolumeName,
				MountPath: setupJobEnvBuildDir,
			},
		},
		SecurityContext: setupJobNonRootSecurityContext(),
	}
	volume := corev1.Volume{
		Name: setupJobEnvBuildVolumeName,
		VolumeSource: corev1.VolumeSource{
			EmptyDir: &corev1.EmptyDirVolumeSource{},
		},
	}
	mount := corev1.VolumeMount{
		Name:      setupJobEnvBuildVolumeName,
		MountPath: setupJobEnvBuildDir,
		ReadOnly:  true,
	}

	return install, volume, mount
}

// baseImagePullPolicy pulls a base image referenced by tag every time and
// one pinned by digest only when it is missing.
//
// REVIEW: PullAlways narrows but does not close the base-tag race: prepare
// resolves the tag to a digest, and the kubelet pulls the tag again later for
// setup-run. A tag moved in between runs the setup in one base and appends its
// layer to another. Closing it needs setup-run to use the digest prepare
// resolved, which the controller only learns after rendering the Pod.
// Reference: the NOTICE above ResolveDigest in `envbuild/pkg/builder/builder.go`.
func baseImagePullPolicy(ref string) corev1.PullPolicy {
	if strings.Contains(ref, "@sha256:") {
		return corev1.PullIfNotPresent
	}

	return corev1.PullAlways
}

// setupJobPlatform returns the platform of the EnvSpec a WorkspaceSetupJob
// builds.
func setupJobPlatform(job *workspacesv1alpha1.WorkspaceSetupJob) (envspec.PlatformSpec, error) {
	spec, err := envspec.ParseJSON([]byte(job.Spec.EnvSpecJSON))
	if err != nil {
		return envspec.PlatformSpec{}, err
	}

	return spec.Platform, nil
}

// DecodeBuildResultFromPods extracts and decodes the structured BuildResult
// JSON written to /dev/termination-log by the envbuilder container.
func DecodeBuildResultFromPods(pods []corev1.Pod) (*report.BuildResult, error) {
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
			// NOTICE: The kubelet keeps at most 4096 bytes of a termination
			// message, so envbuild trims the BuildResult to fit
			// report.MaxTerminationLogBytes. A longer message would reach the
			// controller cut short, as invalid JSON that fails to decode here.
			// Reference: `envbuild/pkg/report/report.go`.
			var res report.BuildResult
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
func ApplyBuildResultToStatus(status *workspacesv1alpha1.WorkspaceSetupJobStatus, res *report.BuildResult) {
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
			Image: truncateString(res.ResolvedEnv.Image, 512),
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
	platform envspec.PlatformSpec,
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
				OS:   corev1.OSName(platform.OS),
				Arch: platform.Arch.String(),
			},
			MountPath:  mountPath,
			SubPath:    overlay.SubPath,
			Activation: overlay.Activation.DeepCopy(),
		},
	}

	return desired
}

// NOTICE: Callers pass the MaxLength of the status field they fill (for
// example 1024 for status.message and 2048 for failedStep.logTail), and
// ApplyBuildResultToStatus caps lists and maps at their MaxItems and
// MaxProperties. The API server rejects the whole status update when one value
// exceeds its marker, so change a limit here and in
// `apis/kubernetes/workspaces/v1alpha1/workspacesetupjob_types.go` together.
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
// setupJobCacheScope keeps the artifacts of each namespace apart: an
// explicit spec.cacheScope only narrows the job's namespace scope, so a job
// cannot name another namespace's scope and reuse or overwrite its images.
func setupJobCacheScope(job *workspacesv1alpha1.WorkspaceSetupJob) string {
	scope := "namespace/" + job.Namespace
	if explicit := strings.TrimSpace(job.Spec.CacheScope); explicit != "" {
		scope += "/" + explicit
	}

	return scope
}
