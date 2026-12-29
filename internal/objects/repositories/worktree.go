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

package repositories

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/objects/repositories/volumeaccess"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

const (
	worktreeBootstrapJobSuffix = "-bootstrap"
	worktreeRepositoryLabel    = metadata.LabelWorktreeRepository
	WorktreeUIDLabel           = metadata.LabelWorktreeUID
	WorktreeExecUIDLabel       = metadata.LabelWorktreeExecUID
	WorktreePathAnnotation     = metadata.AnnotationWorktreePath
	// WorktreeExpandToAnnotation on a Worktree PVC is the size the controller
	// expands the clone to after it binds.
	WorktreeExpandToAnnotation = metadata.AnnotationWorktreeExpandTo
	worktreeManagedByLabel     = "app.kubernetes.io/managed-by"
	worktreeManagedByValue     = "rc"
	GitCheckoutSubcommand      = "checkout"
	// WorktreeBootstrapContainer names the bootstrap checkout container.
	WorktreeBootstrapContainer = "bootstrap"
	// WorktreeBootstrapBackoffLimit retries transient Pod or volume mount
	// failures during bootstrap while PodFailurePolicy fails fast on
	// deterministic Git argument or branch errors.
	WorktreeBootstrapBackoffLimit int32 = 3
	// WorktreeBootstrapExitGitError signals a deterministic Git checkout error
	// that retrying the same command on the same volume cannot resolve.
	WorktreeBootstrapExitGitError int32 = 64
)

// WorktreeVolumeClaim builds the clone of sourceClaimName that plan describes.
// When the clone is larger than its source and expandable is true, the claim
// asks for the source size and records plan.Size in worktreeExpandToAnnotation;
// the controller expands it once it binds.
//
// NOTICE: a clone requested larger than its source gets a larger block device,
// but CSI drivers that copy the source volume keep its filesystem at the
// source size until a NodeExpandVolume call grows it, and Kubernetes makes
// that call only after an expansion of the claim. Expanding the bound claim
// is the documented way to get a larger filesystem. A StorageClass without
// allowVolumeExpansion keeps the old behavior: the full size at creation,
// whatever filesystem size the driver gives it.
// See https://kubernetes.io/docs/concepts/storage/persistent-volumes/#expanding-persistent-volumes-claims
func WorktreeVolumeClaim(
	worktree *repositoriesv1alpha1.Worktree,
	claimName, sourceClaimName string,
	plan worktreeobj.Plan,
	expandable bool,
) *corev1.PersistentVolumeClaim {
	size := plan.Size.DeepCopy()

	var annotations map[string]string

	if expandable && plan.Size.Cmp(plan.SourceSize) > 0 {
		size = plan.SourceSize.DeepCopy()
		annotations = map[string]string{
			WorktreeExpandToAnnotation: plan.Size.String(),
		}
	}

	if retry, ok := worktreeobj.PendingBootstrapRetry(worktree); ok && retry.Reclone {
		if annotations == nil {
			annotations = make(map[string]string, 1)
		}

		annotations[worktreeobj.BootstrapRetryAnnotation] = retry.Raw
	}

	return &corev1.PersistentVolumeClaim{
		Name:        claimName,
		Namespace:   worktree.Namespace,
		Finalizers:  []string{worktreeobj.VolumeProtectionFinalizer},
		Annotations: annotations,
		Labels: map[string]string{
			worktreeManagedByLabel:  worktreeManagedByValue,
			worktreeRepositoryLabel: worktree.Spec.RepositoryRef.Name,
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      slices.Clone(plan.AccessModes),
			StorageClassName: &plan.StorageClassName,
			// A Git checkout requires a mounted filesystem.
			VolumeMode: new(corev1.PersistentVolumeFilesystem),
			DataSource: &corev1.TypedLocalObjectReference{
				Kind: "PersistentVolumeClaim",
				Name: sourceClaimName,
			},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: size},
			},
		},
	}
}

// WorktreeClaimExpandTarget returns the size recorded in
// worktreeExpandToAnnotation when it is a valid quantity.
func WorktreeClaimExpandTarget(claim *corev1.PersistentVolumeClaim) (resource.Quantity, bool) {
	value, ok := claim.Annotations[WorktreeExpandToAnnotation]
	if !ok {
		return resource.Quantity{}, false
	}

	target, err := resource.ParseQuantity(value)
	if err != nil {
		return resource.Quantity{}, false
	}

	return target, true
}

// WorktreeClaimExpanding reports whether claim is still growing to target, and
// a Condition message that carries the resizer's error when there is one. The
// expansion is done once the claim reports target, or once only the node part
// is left: the kubelet grows the filesystem when the next Pod mounts it.
func WorktreeClaimExpanding(claim *corev1.PersistentVolumeClaim, target resource.Quantity) (string, bool) {
	capacity := claim.Status.Capacity[corev1.ResourceStorage]
	if capacity.Cmp(target) >= 0 {
		return "", false
	}

	var message strings.Builder

	fmt.Fprintf(&message, "Child volume is expanding from %s to %s", capacity.String(), target.String())

	for _, condition := range claim.Status.Conditions {
		if condition.Status != corev1.ConditionTrue {
			continue
		}

		switch condition.Type {
		case corev1.PersistentVolumeClaimFileSystemResizePending:
			return "", false
		case corev1.PersistentVolumeClaimControllerResizeError, corev1.PersistentVolumeClaimNodeResizeError:
			fmt.Fprintf(&message, ": %s: %s", condition.Type, condition.Message)
		default:
		}
	}

	return message.String(), true
}

// WorktreeClaimMatches validates immutable explicit storage intent. Clone source
// validation moved to worktreeobj.CloneSourceName so recovery no longer
// compares committed identity to mutable Repository or Worktree status.
// Inherited defaults belong to the existing PVC, including legacy RWX defaults.
func WorktreeClaimMatches(claim *corev1.PersistentVolumeClaim, override *repositoriesv1alpha1.WorktreeStorageSpec) bool {
	if claim.Spec.VolumeMode != nil && *claim.Spec.VolumeMode != corev1.PersistentVolumeFilesystem {
		return false
	}

	if override == nil {
		return true
	}

	if override.StorageClassName != "" && (claim.Spec.StorageClassName == nil || *claim.Spec.StorageClassName != override.StorageClassName) {
		return false
	}

	if len(override.AccessModes) > 0 && !slices.Equal(claim.Spec.AccessModes, override.AccessModes) {
		return false
	}

	currentSize := claim.Spec.Resources.Requests[corev1.ResourceStorage]
	if target, ok := WorktreeClaimExpandTarget(claim); ok && target.Cmp(currentSize) > 0 {
		currentSize = target
	}

	return override.Size == nil || currentSize.Cmp(*override.Size) >= 0
}

func PodUsesPersistentVolumeClaim(pod *corev1.Pod, claimName string) bool {
	for _, volume := range pod.Spec.Volumes {
		if volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == claimName {
			return true
		}
	}

	return false
}

func WorktreePath(worktree *repositoriesv1alpha1.Worktree) string {
	if worktree.Status.WorktreePath != "" {
		return worktree.Status.WorktreePath
	}

	return WorkerMountPath
}

func WorktreeBootstrapJobName(worktree *repositoriesv1alpha1.Worktree) string {
	name := worktree.Name + worktreeBootstrapJobSuffix
	if len(name) <= 63 {
		return name
	}

	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(worktree.Name)))[:10]

	return worktree.Name[:63-len(worktreeBootstrapJobSuffix)-len(digest)-1] + "-" + digest + worktreeBootstrapJobSuffix
}

func BuildWorktreeBootstrapJob(worktree *repositoriesv1alpha1.Worktree, claimName, runnerImage string) *batchv1.Job {
	gitArgs := worktreeCheckoutArgs(worktree)
	volumeRootMountPath := worktreeobj.VolumeRootMountPath(worktree.Name)
	noCheckout := strconv.FormatBool(worktree.Spec.NoCheckout)

	allowPrivilegeEscalation := false
	annotations := map[string]string{
		WorktreePathAnnotation: WorkerMountPath,
	}

	if retry, ok := worktreeobj.ParseBootstrapRetry(worktree); ok {
		annotations[worktreeobj.BootstrapRetryAnnotation] = retry.Raw
	}

	return &batchv1.Job{
		Name:        WorktreeBootstrapJobName(worktree),
		Namespace:   worktree.Namespace,
		Annotations: annotations,
		Labels: map[string]string{
			worktreeManagedByLabel:  worktreeManagedByValue,
			worktreeRepositoryLabel: worktree.Spec.RepositoryRef.Name,
			WorktreeUIDLabel:        string(worktree.UID),
		},
		Spec: batchv1.JobSpec{
			// Keep the checkout result until the controller records it in Worktree status.
			BackoffLimit: new(WorktreeBootstrapBackoffLimit),
			PodFailurePolicy: &batchv1.PodFailurePolicy{
				Rules: []batchv1.PodFailurePolicyRule{{
					Action: batchv1.PodFailurePolicyActionFailJob,
					OnExitCodes: &batchv1.PodFailurePolicyOnExitCodesRequirement{
						ContainerName: new(WorktreeBootstrapContainer),
						Operator:      batchv1.PodFailurePolicyOnExitCodesOpIn,
						Values: []int32{
							WorktreeBootstrapExitGitError,
						},
					},
				}},
			},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{
					Labels: map[string]string{
						WorktreeUIDLabel: string(worktree.UID),
					},
				},
				Spec: corev1.PodSpec{
					RestartPolicy:   corev1.RestartPolicyNever,
					SecurityContext: podspec.AgentPodSecurityContext(),
					Containers: []corev1.Container{{
						Name:       WorktreeBootstrapContainer,
						Image:      runnerImage,
						Command:    []string{"sh"},
						Args:       append([]string{"-ceu", WorktreeBootstrapScript, "worktree-bootstrap", string(worktree.UID), noCheckout}, gitArgs...),
						WorkingDir: volumeRootMountPath,
						Env: []corev1.EnvVar{{
							Name:  "HOME",
							Value: "/tmp",
						}},
						SecurityContext: &corev1.SecurityContext{
							AllowPrivilegeEscalation: &allowPrivilegeEscalation,
							Capabilities: &corev1.Capabilities{
								Drop: []corev1.Capability{allCapabilitiesDrop},
							},
						},
						VolumeMounts: []corev1.VolumeMount{{
							Name:      WorkerVolumeName,
							MountPath: volumeRootMountPath,
						}},
					}},
					Volumes: []corev1.Volume{{
						Name: WorkerVolumeName,
						PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
							ClaimName: claimName,
						},
					}},
				},
			},
		},
	}
}

func worktreeCheckoutArgs(worktree *repositoriesv1alpha1.Worktree) []string {
	gitArgs := []string{GitCheckoutSubcommand}
	if worktree.Spec.Branch != "" {
		gitArgs = append(gitArgs, "-b", worktree.Spec.Branch)
	}

	if worktree.Spec.ResetBranch != "" {
		gitArgs = append(gitArgs, "-B", worktree.Spec.ResetBranch)
	}

	if worktree.Spec.Detach {
		gitArgs = append(gitArgs, "--detach")
	}

	if worktree.Spec.Orphan {
		gitArgs = append(gitArgs, "--orphan", worktree.Name)
	}

	if worktree.Spec.Branch == "" && worktree.Spec.ResetBranch == "" && !worktree.Spec.Detach && !worktree.Spec.Orphan && worktree.Spec.Ref == "" {
		gitArgs = append(gitArgs, "-b", worktree.Name)
	}

	if worktree.Spec.Ref != "" {
		gitArgs = append(gitArgs, worktree.Spec.Ref)
	}

	return gitArgs
}

// WorktreeBootstrapScript checks out a Worktree in the clone of its
// Repository volume. Its arguments are the Worktree UID, the no-checkout flag,
// and the git checkout arguments.
//
// NOTICE: the script records the checkout in the Git directory of the
// volume, as the Worktree UID in rc-worktree-checkout, and does nothing when
// the record names this Worktree. A Job recreated for a volume it already
// checked out must not run the checkout again: it would fail on an existing
// branch, move HEAD, or, with no-checkout, clean the user's files. A volume
// cloned from another Worktree carries that Worktree's UID and is checked
// out normally. A volume without a record whose HEAD is already the branch
// that `checkout -b` or `--orphan` would create, and whose branch was born in
// this volume, is a finished checkout from before the record existed: the
// script records it instead of failing on the existing branch. The branch was
// born here when it is still unborn (an orphan without commits) or when its
// oldest reflog entry is the one `checkout -b` ("branch: Created from") or
// the first orphan commit ("commit (initial)") writes. A fresh clone is never
// adopted: the Repository checkout makes its branch with `reset --hard`
// ("reset: moving to"), so the requested ref and the no-checkout clean still
// run, and `checkout -b` on that existing branch fails.
//
// Source: https://github.com/git/git/blob/v2.47.0/branch.c#L628 ("branch: Created from %s")
// Source: https://github.com/git/git/blob/v2.47.0/builtin/commit.c#L1770 ("commit (initial)")
// Source: https://github.com/git/git/blob/v2.47.0/sequencer.c#L1287-L1288 (the ": " before the commit subject)
//
// NOTICE: the adoption reads the branch reflog. A volume whose reflog entry
// expired (gc.reflogExpire, 90 days by default) is not adopted and its
// checkout fails on the existing branch, as it did before the adoption.
const WorktreeBootstrapScript = `
git config --global --add safe.directory "$PWD"
worktree_uid="$1"
no_checkout="$2"
shift 2
git_dir="$(git -C "$PWD" rev-parse --absolute-git-dir)"
record="$git_dir/rc-worktree-checkout"
if [ -f "$record" ] && [ "$(cat "$record")" = "$worktree_uid" ]; then
  echo "Worktree $worktree_uid is already checked out in this volume"
  exit 0
fi
rm -f "$git_dir/index.lock"
create_branch=""
prev=""
for arg in "$@"; do
  if [ "$prev" = "-b" ] || [ "$prev" = "--orphan" ]; then create_branch="$arg"; fi
  prev="$arg"
done
if [ ! -f "$record" ] && [ -n "$create_branch" ] &&
  [ "$(git -C "$PWD" symbolic-ref --quiet --short HEAD 2>/dev/null || true)" = "$create_branch" ]; then
  first_entry="unborn"
  if git -C "$PWD" rev-parse --verify --quiet "refs/heads/$create_branch" >/dev/null; then
    first_entry="$(git -C "$PWD" reflog show --format=%gs "refs/heads/$create_branch" -- 2>/dev/null | tail -n 1)"
  fi
  case "$first_entry" in
  unborn | "branch: Created from "* | "commit (initial): "*)
    if [ "$no_checkout" = "true" ] && [ -n "$(git -C "$PWD" ls-files)" ]; then
      git -C "$PWD" read-tree --empty
      git -C "$PWD" clean -ffdx
    fi
    echo "Worktree $worktree_uid found branch $create_branch already checked out"
    printf '%s' "$worktree_uid" > "$record"
    exit 0
    ;;
  esac
fi
err_file="$HOME/rc-worktree-checkout.err"
status=0
git -C "$PWD" -c checkout.workers=8 -c checkout.thresholdForParallelism=100 "$@" 2>"$err_file" || status=$?
cat "$err_file" >&2
if [ "$status" -ne 0 ]; then
  if grep -Eqi 'invalid reference|did not match any file|not a valid branch name|already exists|not a commit|cannot be used with|fatal: option' "$err_file"; then
    exit 64
  fi
  exit "$status"
fi
if [ "$no_checkout" = "true" ]; then
  git -C "$PWD" read-tree --empty
  git -C "$PWD" clean -ffdx
fi
git -C "$PWD" rev-parse --verify HEAD || git -C "$PWD" symbolic-ref --quiet HEAD
printf '%s' "$worktree_uid" > "$record"
`

// CloneHolder identifies a Worktree's clone reservation on its Repository.
func CloneHolder(worktree *repositoriesv1alpha1.Worktree) holdset.Holder {
	return volumeaccess.Holder(volumeaccess.KindWorktree, worktree, volumeaccess.Clone)
}
