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

// Package workspace provides cohesive request-scoped domain wrappers,
// stateful collaborators (HotMounter, Archiver), and multi-model leaf actions
// for reconciling Workspace resources.
package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/nekomeowww/rc/pkg/k8s/conditions"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	"github.com/nekomeowww/rc/internal/models/homeclaims"
	"github.com/nekomeowww/rc/internal/models/runtimedefinitions"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	"github.com/nekomeowww/rc/internal/models/workspaceaccess"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	workspaceRootMountPath  = "/workspace"
	repositoryRootMountPath = "/repository"
)

// Workspace is a request-scoped domain wrapper pairing a Workspace CR with its
// resolved plan and observed Home PVC / runtime Pod. It never holds a
// context.Context or a Kubernetes client and never mutates Raw.Status directly.
type Workspace struct {
	Raw  *workspacesv1alpha1.Workspace
	Plan *workspaceobj.ResolvedWorkspace
	Home *corev1.PersistentVolumeClaim
	Pod  *corev1.Pod
	// Recorded is the status as it was persisted when the pass started. Steps
	// that must not run before their result is persisted compare against it.
	Recorded *workspacesv1alpha1.WorkspaceStatus
}

// New constructs a Workspace domain wrapper around raw.
func New(raw *workspacesv1alpha1.Workspace) *Workspace {
	return &Workspace{Raw: raw}
}

func (ws *Workspace) DesiredSuspended() bool {
	return workspaceobj.PlanDesiredState(ws.Raw.Spec) == workspacesv1alpha1.WorkspaceDesiredStateSuspended
}

func (ws *Workspace) IsLinux() bool {
	return ws.Plan != nil && ws.Plan.Runtime.OS() == corev1.Linux
}

func (ws *Workspace) IsDarwin() bool {
	return ws.Plan != nil && ws.Plan.Runtime.OS() == podspec.Darwin
}

func (ws *Workspace) IsHyperVVM() bool {
	return ws.Plan != nil && ws.Plan.Runtime.IsHyperVVM()
}

// UsesHomePVC reports whether this Workspace backs its home directory with a
// Kubernetes PersistentVolumeClaim. Darwin and Hyper-V VM runtimes use
// node-local VM storage instead.
func (ws *Workspace) UsesHomePVC() bool {
	return !ws.IsDarwin() && !ws.IsHyperVVM()
}

func (ws *Workspace) RunnerImage() string {
	if ws.Plan == nil {
		return ""
	}

	return ws.Plan.ManagerConfig.HotMountImage
}

func (ws *Workspace) HomeBound() bool {
	return ws.Home != nil && homeclaims.IsBound(ws.Home)
}

func (ws *Workspace) PodOwned() bool {
	return ws.Pod != nil && runtimepods.IsOwnedBy(ws.Pod, ws.Raw)
}

// HomeNode returns the Kubernetes node name pinned to ws's local Home PVC when
// known (preferring the PVC's volume.kubernetes.io/selected-node annotation,
// falling back to an owned runtime Pod's Spec.NodeName).
func (ws *Workspace) HomeNode() string {
	if ws.Home != nil {
		if node := strings.TrimSpace(ws.Home.Annotations[volumeclaim.SelectedNodeAnnotation]); node != "" {
			return node
		}
	}
	if ws.PodOwned() {
		if node := strings.TrimSpace(ws.Pod.Spec.NodeName); node != "" {
			return node
		}
	}

	return ""
}

// LoadPodLive loads the runtime Pod directly from the live APIReader into ws.Pod.
func (ws *Workspace) LoadPodLive(ctx context.Context, live client.Reader) error {
	pod, err := runtimepods.FindOneLiveOf(ctx, live, ws.Raw)
	if err != nil {
		return fmt.Errorf("get Workspace runtime Pod: %w", err)
	}

	ws.Pod = pod

	return nil
}

// ResolveRuntime validates a new Home clone source (when applicable), fetches
// RuntimeDefinitions, and resolves ws.Plan.RuntimeDef.
func (ws *Workspace) ResolveRuntime(ctx context.Context, kube client.Reader, live client.Reader) error {
	// Only a new clone needs its source; a recorded missing Home must reach
	// lost-volume or archived-volume handling without requiring the original
	// Environment PVC to still exist.
	if ws.Home == nil && ws.Plan.SourceClaimName != "" &&
		homeclaims.NeedsProvisioning(ws.Raw) && !homeclaims.RecoverableFromArchive(ws.Raw) {
		sourceClaim, err := getCachedClaim(ctx, kube, ws.Plan.SourceEnvironment.Namespace, ws.Plan.SourceClaimName)
		if err != nil {
			return fmt.Errorf("get source PVC %s: %w", ws.Plan.SourceClaimName, err)
		}

		mode, err := environmentclaims.ValidateCloneSource(ws.Plan.SourceEnvironment, ws.Plan.SourceClaimName, sourceClaim)
		if err != nil {
			return err
		}

		ws.Plan.HomeVolume.CloneFrom = cfval.Inherited(mode)
	}

	if !ws.DesiredSuspended() && !ws.HomeBound() && homeclaims.RecoverableFromArchive(ws.Raw) {
		mode, err := snapshotSourceMode(ctx, live, ws.Raw)
		if err != nil {
			return err
		}
		if mode != "" {
			if ws.Home != nil && homeclaims.IsBlockVolume(ws.Home) != (mode == corev1.PersistentVolumeBlock) {
				return conditions.Block(workspaceobj.ReasonIncompatibleRuntimeCapabilities,
					fmt.Sprintf("Pending home PVC conflicts with snapshot volumeMode=%s", mode))
			}

			ws.Plan.HomeVolume.RestoreFrom = cfval.Inherited(mode)
		}
	}

	runtimeDefs, err := runtimedefinitions.FindAll(ctx, kube)
	if err != nil {
		return err
	}

	return ws.Plan.ResolveRuntime(ws.Raw, ws.Home, runtimeDefs, ws.Pod != nil)
}

// ApplyObservedHome records observed Home PVC attributes onto ws.Plan and
// verifies its environment pin match.
func (ws *Workspace) ApplyObservedHome() error {
	if ws.Home == nil {
		return nil
	}

	ws.Plan.HomeClaimName = ws.Home.Name

	ws.Plan.HomeClaimUID = ws.Home.UID
	ws.Plan.HomeClaimUnbound = !ws.HomeBound()
	ws.Plan.HomeBlockVolume = ws.Plan.RuntimeDef.HomeVolume.Effective == corev1.PersistentVolumeBlock
	ws.Plan.HomeReadWriteOncePod = homeclaims.IsReadWriteOncePod(ws.Home)

	err := workspaceobj.PlanHomeEnvironmentMatch(ws.Home, ws.Plan)
	if err != nil {
		return err
	}

	ws.Plan.RestoreImageFromHome(ws.Raw, ws.Home)

	return nil
}

// SyncHomeSize expands the Home PVC online when desired exceeds its current
// request and records observed capacity/resize status onto ws.Plan.
func (ws *Workspace) SyncHomeSize(ctx context.Context, kube client.Client) error {
	if ws.Home == nil {
		return nil
	}

	// NOTICE: raw resize patch of a spec field, which no Pass method writes. It
	// patches to the target value, so a patch from a stale copy is idempotent.
	capacity, resizeCond, err := workspaceobj.SyncPVCSize(ctx, kube, ws.Home, ws.Plan.Storage.Size)
	if err != nil {
		return err
	}

	ws.Plan.HomeStorageCapacity = capacity
	ws.Plan.StorageResizing = resizeCond
	ws.Plan.StorageResizingEvaluated = true

	return nil
}

// SyncAccess reconciles the Workspace ServiceAccount and RBAC when the
// Workspace automounts the default Workspace ServiceAccount token.
func (ws *Workspace) SyncAccess(ctx context.Context, kube client.Client) error {
	if !ws.Plan.AutomountSAToken || ws.Plan.ServiceAccount != workspaceaccess.ServiceAccountName {
		return nil
	}

	// NOTICE: raw server-side apply. The ServiceAccount, Role, and RoleBinding
	// are shared by every Workspace in the namespace and have no Workspace
	// controller reference, so Pass.Create, which sets one, does not apply. They
	// are applied by a fixed name, so a stale cache repeats an apply and never
	// creates a duplicate.
	return workspaceaccess.Upsert(ctx, kube, ws.Raw.Namespace)
}

// PodNeedsRebuild reports whether ws.Pod must be replaced because its plan
// fingerprint differs from fingerprint, or because a resource that cannot be
// resized in place changed.
func (ws *Workspace) PodNeedsRebuild(fingerprint string, desired corev1.ResourceRequirements) (bool, bool) {
	if ws.Pod == nil {
		return false, false
	}

	planChanged := runtimepods.PlanFingerprint(ws.Pod) != fingerprint
	resourcesChanged := !planChanged && workspaceobj.IsWorkspacePodRebuildRequiredForResourcesChanges(ws.Pod, desired, ws.Plan)

	return planChanged, resourcesChanged
}

// PodNeedsDevicesMount reports whether a Pod that supports device mounts
// (for example one adopted from a WarmPool or started before upgrade)
// lacks the rc-devices Projected Secret volume while at least one Device
// is attached to the Workspace.
func (ws *Workspace) PodNeedsDevicesMount(ctx context.Context, kube client.Client) (bool, error) {
	if !ws.Plan.Runtime.SupportsDevicesMount() {
		return false, nil
	}

	if slices.ContainsFunc(ws.Pod.Spec.Volumes, func(vol corev1.Volume) bool {
		return vol.Name == podspec.DevicesVolumeName
	}) {
		return false, nil
	}

	key := client.ObjectKey{
		Namespace: ws.Raw.Namespace,
		Name:      deviceobj.WorkspaceDevicesSecretName(ws.Raw.Name),
	}

	secret := new(corev1.Secret)
	err := kube.Get(ctx, key, secret)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("get Workspace devices Secret %s: %w", key.Name, err)
	}

	return workspaceDevicesSecretHasEntries(ctx, secret), nil
}

// NOTICE: The manifest.json key and {"devices":[...]} shape must match
// devices.WorkspaceManifest in internal/objects/devices/manifest.go.
func workspaceDevicesSecretHasEntries(ctx context.Context, secret *corev1.Secret) bool {
	var manifest struct {
		Devices []json.RawMessage `json:"devices"`
	}

	err := json.Unmarshal(secret.Data[deviceobj.WorkspaceDevicesManifestKey], &manifest)
	if err != nil {
		logf.FromContext(ctx).V(1).Info("Failed to parse Workspace devices manifest", "secret", secret.Name, "error", err)

		return false
	}

	return len(manifest.Devices) > 0
}

// AdoptPlanFingerprint records fingerprint on a runtime Pod that has no plan
// fingerprint: one an older manager created, or a claimed warm Pod. The Pod
// adopts the current plan and is not replaced or Outdated for it (ADR 0016,
// "First fingerprint").
func (ws *Workspace) AdoptPlanFingerprint(ctx context.Context, kube client.Client, fingerprint string) error {
	if ws.Pod == nil || runtimepods.PlanFingerprint(ws.Pod) != "" {
		return nil
	}

	before := ws.Pod.DeepCopy()
	if ws.Pod.Annotations == nil {
		ws.Pod.Annotations = make(map[string]string)
	}

	ws.Pod.Annotations[workspaceobj.WorkspacePlanFingerprintAnnotation] = fingerprint

	// NOTICE: raw patch, locked on the resourceVersion the pass read. A stale
	// copy fails with 409 and the next pass reads again. Pass.Apply would record
	// no expectation for a patch either, and it cannot remove a label.
	err := runtimepods.PatchWithOptimisticLock(ctx, kube, before, ws.Pod)
	if err != nil {
		return fmt.Errorf("record the plan fingerprint of an adopted runtime Pod: %w", err)
	}

	logf.FromContext(ctx).Info("Recorded plan fingerprint on adopted Workspace runtime Pod", "name", ws.Pod.Name)

	return nil
}

// SyncPodMetadata patches mutable Pod labels and annotations from
// spec.podMetadata when they differ from the running Pod.
func (ws *Workspace) SyncPodMetadata(ctx context.Context, kube client.Client) error {
	if ws.Pod == nil {
		return nil
	}

	before := ws.Pod.DeepCopy()
	if !workspaceobj.ApplyWorkspacePodMetadata(ws.Pod, ws.Raw.Spec.PodMetadata) {
		return nil
	}

	// NOTICE: raw patch, locked on the resourceVersion the pass read. A stale
	// copy fails with 409 and the next pass reads again. Pass.Apply would record
	// no expectation for a patch either, and it cannot remove a label.
	err := runtimepods.PatchWithOptimisticLock(ctx, kube, before, ws.Pod)
	if err != nil {
		return fmt.Errorf("update Workspace runtime Pod metadata: %w", err)
	}

	logf.FromContext(ctx).Info("Updated Workspace runtime Pod metadata", "name", ws.Pod.Name)

	return nil
}

// SyncPodResources applies in-place CPU/memory resize updates and updates
// resource/config-outdated observations onto ws.Plan.
func (ws *Workspace) SyncPodResources(ctx context.Context, kube client.Client) error {
	// NOTICE: raw resize patch of a spec field, which no Pass method writes. It
	// patches to the target value, so a patch from a stale copy is idempotent.
	allocated, resizeCond, err := workspaceobj.SyncPodResources(ctx, kube, ws.Pod, ws.Plan.GPUPlan.Resources)
	if err != nil {
		return err
	}

	ws.Plan.AllocatedResources = allocated
	ws.Plan.ResourcesResizing = resizeCond
	ws.Plan.ResourcesResizingChecked = true

	return nil
}

// DeletePod deletes ws.Pod with a UID precondition.
func (ws *Workspace) DeletePod(ctx context.Context, kube client.Client) error {
	if ws.Pod == nil {
		return nil
	}

	// NOTICE: raw delete with a UID precondition, so a stale copy never deletes
	// a replacement Pod. Candidate to move to Pass.Delete.
	return runtimepods.Delete(ctx, kube, ws.Pod)
}

// getCachedClaim reads a PersistentVolumeClaim from the informer cache and
// returns nil when it does not exist.
func getCachedClaim(ctx context.Context, kube client.Reader, namespace, name string) (*corev1.PersistentVolumeClaim, error) {
	if name == "" {
		return nil, nil
	}

	return getCached[corev1.PersistentVolumeClaim](ctx, kube, client.ObjectKey{Namespace: namespace, Name: name})
}

// getCached reads key from the informer cache and returns nil when it does
// not exist.
func getCached[T any, P interface {
	*T
	client.Object
}](ctx context.Context, kube client.Reader, key client.ObjectKey) (P, error) {
	obj := P(new(T))

	err := kube.Get(ctx, key, obj)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, nil
		}

		return nil, fmt.Errorf("get cached %T %s: %w", obj, key, err)
	}

	return obj, nil
}

// requireCached reads key from the informer cache and returns a BlockedError with
// reason and message when it does not exist. A watch on the kind wakes the
// Workspace when it appears.
func requireCached[T any, P interface {
	*T
	client.Object
}](ctx context.Context, kube client.Reader, key client.ObjectKey, reason, message string) (P, error) {
	obj, err := getCached[T, P](ctx, kube, key)
	if err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, conditions.Block(reason, message)
	}

	return obj, nil
}
