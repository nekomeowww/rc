// Package volumeclaim separates rc resource identities from their PVC names.
// Controllers and clients share this policy so a CLI preflight checks exactly
// the name that the controller will allocate.
package volumeclaim

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// Role identifies an independently owned persistent volume within an rc kind.
type Role string

const (
	// Repository stores a Repository's parent checkout.
	Repository Role = "repository"
	// Worktree stores an independent cloned checkout.
	Worktree Role = "worktree"
	// WorkspaceHome stores a Workspace's writable home.
	WorkspaceHome Role = "workspace"
	// EnvironmentCurrent stores an Environment's initial committed home.
	EnvironmentCurrent Role = "environment-current"
	// EnvironmentDraft stores a mutable home for the next Environment revision.
	EnvironmentDraft Role = "environment-draft"
	// EnvironmentBuild stores what a replay of an Environment's EnvSpec
	// wrote, for the revision the replay produces.
	EnvironmentBuild Role = "environment-build"
)

// Name returns a predictable DNS subdomain for a new PVC. Revision is used only
// for Environment roles. Existing consumers must read their resource's status.
// Long names retain a SHA-256 suffix over the complete untruncated name, using
// the same stable hashing family as rc's resource and Lease naming policies.
func Name(role Role, name string, revision int64) string {
	var full string

	switch role {
	case EnvironmentCurrent:
		full = fmt.Sprintf("environment-%s-current-%d", name, revision)
	case EnvironmentDraft:
		full = fmt.Sprintf("environment-%s-draft-%d", name, revision)
	case EnvironmentBuild:
		full = fmt.Sprintf("environment-%s-build-%d", name, revision)
	case WorkspaceHome:
		full = "workspace-" + name + "-home"
	default:
		full = string(role) + "-" + name
	}
	// PVC metadata names allow 253 bytes. Hash the full name before shortening
	// so equal prefixes and different roles/revisions do not collapse together.
	if len(full) <= 253 {
		return full
	}

	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(full)))[:16]

	return strings.TrimRight(full[:253-len(digest)-1], "-.") + "-" + digest
}

// WorkspaceEnvironmentName returns an unambiguous DNS subdomain for a PVC
// holding a Prefix environment materialized for a Workspace. Because both
// workspace and environment names may contain hyphens, a short SHA-256
// digest over the NUL-separated pair prevents ("a-b", "c") from colliding
// with ("a", "b-c").
func WorkspaceEnvironmentName(workspace, environment string) string {
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(workspace+"\x00"+environment)))[:16]

	full := fmt.Sprintf("workspace-%s-env-%s-%s", workspace, environment, digest)
	if len(full) <= 253 {
		return full
	}

	return strings.TrimRight(full[:253-len(digest)-1], "-.") + "-" + digest
}

func legacyName(role Role, name string, revision int64) string {
	switch role {
	case EnvironmentCurrent:
		return fmt.Sprintf("%s-current-%d", name, revision)
	case EnvironmentDraft:
		return fmt.Sprintf("%s-draft-%d", name, revision)
	default:
		return name
	}
}

// ConflictError reports the actual PVC owner without permitting adoption.
// A same-name CR recreated with a new UID is a different owner.
type ConflictError struct {
	message     string
	terminating bool
}

func (e *ConflictError) Error() string { return e.message }

// IsConflict distinguishes a permanent ownership conflict from an API failure.
func IsConflict(err error) bool {
	var conflict *ConflictError
	return errors.As(err, &conflict)
}

// IsTerminating reports a conflict with a PVC that is already being deleted.
// Unlike other conflicts it resolves itself once the deletion finishes, so a
// caller can wait for it instead of failing.
func IsTerminating(err error) bool {
	var conflict *ConflictError
	return errors.As(err, &conflict) && conflict.terminating
}

// CheckOwner rejects unowned, foreign-owned, or terminating PVCs. It must run
// before mounting, promoting, changing, or deleting an existing managed claim.
func CheckOwner(claim *corev1.PersistentVolumeClaim, owner client.Object) error {
	if owner.GetUID() != "" && metav1.IsControlledBy(claim, owner) && claim.DeletionTimestamp.IsZero() {
		return nil
	}

	actual := "no controller owner"
	if reference := metav1.GetControllerOf(claim); reference != nil {
		actual = fmt.Sprintf("%s %s (UID %s)", reference.Kind, reference.Name, reference.UID)
	}

	if !claim.DeletionTimestamp.IsZero() {
		actual += "; PVC is terminating"
	}

	return &ConflictError{
		message: fmt.Sprintf(
			"PVC %s/%s cannot be used by %T %s (UID %s): %s",
			claim.Namespace, claim.Name, owner, owner.GetName(), owner.GetUID(), actual,
		),
		terminating: !claim.DeletionTimestamp.IsZero(),
	}
}

// Resolve pins recorded names, recovers an owned legacy PVC after an interrupted
// status update, and otherwise selects the typed name. It never adopts a PVC or
// changes a recorded identity. API errors are propagated, not treated as absence.
// The returned claim is the PVC read under the resolved name, or nil when it does
// not exist yet; callers reuse it instead of reading and checking it again.
func Resolve(
	ctx context.Context,
	reader client.Reader,
	owner client.Object,
	role Role,
	revision int64,
	recorded string,
) (string, *corev1.PersistentVolumeClaim, error) {
	if recorded != "" {
		claim, err := lookup(ctx, reader, owner, recorded)
		return recorded, claim, err
	}

	legacy := new(corev1.PersistentVolumeClaim)
	legacyKey := client.ObjectKey{
		Namespace: owner.GetNamespace(),
		Name:      legacyName(role, owner.GetName(), revision),
	}

	err := reader.Get(ctx, legacyKey, legacy)
	if err == nil && owner.GetUID() != "" && metav1.IsControlledBy(legacy, owner) {
		return legacy.Name, legacy, CheckOwner(legacy, owner)
	}

	if err != nil && !apierrors.IsNotFound(err) {
		return "", nil, fmt.Errorf("get: %w", err)
	}

	name := Name(role, owner.GetName(), revision)
	claim, err := lookup(ctx, reader, owner, name)

	return name, claim, err
}

// ResolveWorkspaceEnvironment resolves a Prefix environment PVC owned by a
// Workspace, using recorded when set or deriving the unambiguous
// WorkspaceEnvironmentName otherwise, and checks ownership.
func ResolveWorkspaceEnvironment(
	ctx context.Context,
	reader client.Reader,
	owner client.Object,
	workspace string,
	environment string,
	recorded string,
) (string, *corev1.PersistentVolumeClaim, error) {
	name := recorded
	if name == "" {
		name = WorkspaceEnvironmentName(workspace, environment)
	}

	claim, err := lookup(ctx, reader, owner, name)

	return name, claim, err
}

// lookup reads a PVC by name and checks its owner. A missing PVC returns nil
// without error; a present PVC is returned even when the owner check fails.
func lookup(
	ctx context.Context,
	reader client.Reader,
	owner client.Object,
	name string,
) (*corev1.PersistentVolumeClaim, error) {
	claim := new(corev1.PersistentVolumeClaim)

	err := reader.Get(ctx, client.ObjectKey{Namespace: owner.GetNamespace(), Name: name}, claim)
	if err != nil {
		return nil, client.IgnoreNotFound(err)
	}

	return claim, CheckOwner(claim, owner)
}

// Preflight checks the typed PVC selected by the caller before creating a CR.
// Other CR kinds may share its name; only occupancy of its typed PVC matters.
// Callers choose the role/revision and skip resources that do not allocate PVCs.
// This is advisory: controllers recheck ownership because creation can race.
func Preflight(ctx context.Context, reader client.Reader, owner client.Object, role Role, revision int64) error {
	_, err := lookup(ctx, reader, owner, Name(role, owner.GetName(), revision))
	if err != nil {
		return fmt.Errorf("PVC preflight for %s/%s: %w", owner.GetNamespace(), owner.GetName(), err)
	}

	return nil
}

// PodUsesClaim reports whether pod mounts the named PersistentVolumeClaim.
func PodUsesClaim(pod *corev1.Pod, claimName string) bool {
	if pod == nil || claimName == "" {
		return false
	}

	for _, volume := range pod.Spec.Volumes {
		if volume.PersistentVolumeClaim != nil && volume.PersistentVolumeClaim.ClaimName == claimName {
			return true
		}
	}

	return false
}

// ActivePodsUsingClaim lists non-terminal (not Succeeded/Failed) Pods in
// namespace that mount claimName.
func ActivePodsUsingClaim(ctx context.Context, reader client.Reader, namespace, claimName string) ([]string, error) {
	if claimName == "" {
		return nil, nil
	}

	pods := new(corev1.PodList)

	err := reader.List(ctx, pods, client.InNamespace(namespace))
	if err != nil {
		return nil, fmt.Errorf("list Pods using PersistentVolumeClaim %s/%s: %w", namespace, claimName, err)
	}

	consumers := make([]string, 0)

	for index := range pods.Items {
		pod := &pods.Items[index]
		if pod.Status.Phase != corev1.PodSucceeded && pod.Status.Phase != corev1.PodFailed && PodUsesClaim(pod, claimName) {
			consumers = append(consumers, pod.Name)
		}
	}

	return consumers, nil
}

// ObservedCapacity returns a copy of claim's reported storage capacity when
// present and positive, or nil otherwise.
func ObservedCapacity(claim *corev1.PersistentVolumeClaim) *resource.Quantity {
	if claim == nil {
		return nil
	}

	quantity, ok := claim.Status.Capacity[corev1.ResourceStorage]
	if !ok || quantity.Sign() <= 0 {
		return nil
	}

	copied := quantity.DeepCopy()

	return &copied
}

// IsResizeRejectedError reports whether the API server permanently rejected a
// PersistentVolumeClaim expansion request.
func IsResizeRejectedError(err error) bool {
	return apierrors.IsInvalid(err) ||
		apierrors.IsBadRequest(err) ||
		apierrors.IsForbidden(err)
}
