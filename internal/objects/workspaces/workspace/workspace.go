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
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	"github.com/nekomeowww/rc/internal/models/homeclaims"
	"github.com/nekomeowww/rc/internal/models/runtimedefinitions"
	"github.com/nekomeowww/rc/internal/models/runtimepods"
	"github.com/nekomeowww/rc/internal/models/workspaceaccess"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/pkg/cfval"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	WarmPoolAdoptedTopologyPendingAnnotation = metadata.AnnotationWarmPoolTopologyPending
	WarmPoolTopologyPendingValue             = "pending"

	workspaceRootMountPath  = "/workspace"
	repositoryRootMountPath = "/repository"
)

// Workspace is a request-scoped domain wrapper pairing a Workspace CR with its
// resolved plan and observed Home PVC / runtime Pod. It never holds a
// context.Context or reconcilex.Session and never mutates Raw.Status directly.
type Workspace struct {
	Raw  *workspacesv1alpha1.Workspace
	Plan *workspaceobj.ResolvedWorkspace
	Home *corev1.PersistentVolumeClaim
	Pod  *corev1.Pod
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
	return ws.Plan != nil && ws.Plan.Runtime.OS() == rcplatform.Darwin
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

// LoadPod loads the runtime Pod from the informer cache into ws.Pod.
func (ws *Workspace) LoadPod(session reconcilex.Session) error {
	pod, err := runtimepods.FindOneOf(session, ws.Raw)
	if err != nil {
		return fmt.Errorf("get Workspace runtime Pod: %w", err)
	}

	ws.Pod = pod

	return nil
}

// LoadPodLive loads the runtime Pod directly from the live APIReader into ws.Pod.
func (ws *Workspace) LoadPodLive(session reconcilex.Session) error {
	pod, err := runtimepods.FindOneLiveOf(session, ws.Raw)
	if err != nil {
		return fmt.Errorf("get Workspace runtime Pod: %w", err)
	}

	ws.Pod = pod

	return nil
}

// LoadHome resolves and loads the Workspace's Home PVC (cached first, falling
// back to live APIReader when absent). Darwin and Hyper-V VM Workspaces have
// no Home PVC.
func (ws *Workspace) LoadHome(session reconcilex.Session) error {
	if !ws.UsesHomePVC() {
		ws.Home = nil
		if ws.Plan != nil {
			ws.Plan.HomeClaimName = ""
		}

		return nil
	}

	homeName, homeClaim, err := homeclaims.FindOneOf(session, ws.Raw)
	if err == nil && homeClaim == nil {
		// Verify absence against live APIReader before provisioning or reporting VolumeClaimLost.
		homeName, homeClaim, err = homeclaims.FindOneLiveOf(session, ws.Raw)
	}
	if err != nil {
		return err
	}

	ws.Home = homeClaim
	if ws.Plan != nil {
		if homeClaim != nil || ws.Raw.Status.HomeVolumeClaimName != "" {
			ws.Plan.HomeClaimName = homeName
		} else {
			ws.Plan.HomeClaimName = ""
		}
	}

	return nil
}

// ResolveRuntime validates a new Home clone source (when applicable), fetches
// RuntimeDefinitions, and resolves ws.Plan.RuntimeDef.
func (ws *Workspace) ResolveRuntime(session reconcilex.Session) error {
	// Only a new clone needs its source; a recorded missing Home must reach
	// lost-volume or archived-volume handling without requiring the original
	// Environment PVC to still exist.
	if ws.Home == nil && ws.Plan.SourceClaimName != "" &&
		homeclaims.NeedsProvisioning(ws.Raw) && !homeclaims.RecoverableFromArchive(ws.Raw) {
		sourceClaim, err := environmentclaims.FindOneLive(session, ws.Plan.SourceEnvironment.Namespace, ws.Plan.SourceClaimName)
		if err != nil {
			return fmt.Errorf("get source PVC %s: %w", ws.Plan.SourceClaimName, err)
		}

		mode, err := environmentclaims.ValidateCloneSource(ws.Plan.SourceEnvironment, ws.Plan.SourceClaimName, sourceClaim, workspaceobj.DefaultDependencyRequeue)
		if err != nil {
			return err
		}

		ws.Plan.HomeVolume.CloneFrom = cfval.Inherited(mode)
	}

	if !ws.DesiredSuspended() && !ws.HomeBound() && homeclaims.RecoverableFromArchive(ws.Raw) {
		mode, err := snapshotSourceMode(session, ws.Raw)
		if err != nil {
			return err
		}
		if mode != "" {
			if ws.Home != nil && homeclaims.IsBlockVolume(ws.Home) != (mode == corev1.PersistentVolumeBlock) {
				return reconcilex.PermanentRejection(workspaceobj.ReasonIncompatibleRuntimeCapabilities,
					fmt.Sprintf("Pending home PVC conflicts with snapshot volumeMode=%s", mode))
			}

			ws.Plan.HomeVolume.RestoreFrom = cfval.Inherited(mode)
		}
	}

	runtimeDefs, err := runtimedefinitions.FindAll(session)
	if err != nil {
		return err
	}

	return ws.Plan.ResolveRuntime(ws.Raw, ws.Home, runtimeDefs)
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
func (ws *Workspace) SyncHomeSize(session reconcilex.Session) error {
	if ws.Home == nil {
		return nil
	}

	capacity, resizeCond, err := workspaceobj.SyncPVCSize(session, ws.Home, ws.Plan.Storage.Size)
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
func (ws *Workspace) SyncAccess(session reconcilex.Session) error {
	if !ws.Plan.AutomountSAToken || ws.Plan.ServiceAccount != workspaceaccess.ServiceAccountName {
		return nil
	}

	return workspaceaccess.Upsert(session, ws.Raw.Namespace)
}

// PodNeedsRebuild reports whether ws.Pod must be replaced due to a topology
// change or a non-resizable resource change.
func (ws *Workspace) PodNeedsRebuild(expectedTopology string, desired corev1.ResourceRequirements) (bool, bool) {
	if ws.Pod == nil {
		return false, false
	}

	topologyChanged := runtimepods.Topology(ws.Pod) != expectedTopology
	resourcesChanged := !topologyChanged && workspaceobj.IsWorkspacePodRebuildRequiredForResourcesChanges(ws.Pod, desired, ws.Plan)

	return topologyChanged, resourcesChanged
}

// PodNeedsDevicesMount reports whether a Pod that supports device mounts
// (for example one adopted from a WarmPool or started before upgrade)
// lacks the rc-devices Projected Secret volume while at least one Device
// is attached to the Workspace.
func (ws *Workspace) PodNeedsDevicesMount(session reconcilex.Session) (bool, error) {
	if !ws.Plan.Runtime.SupportsDevicesMount() {
		return false, nil
	}

	if slices.ContainsFunc(ws.Pod.Spec.Volumes, func(vol corev1.Volume) bool {
		return vol.Name == rcplatform.DevicesVolumeName
	}) {
		return false, nil
	}

	key := client.ObjectKey{
		Namespace: ws.Raw.Namespace,
		Name:      deviceobj.WorkspaceDevicesSecretName(ws.Raw.Name),
	}

	secret, err := session.Kube().GetCachedOne[*corev1.Secret](session, key)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}

		return false, fmt.Errorf("get Workspace devices Secret %s: %w", key.Name, err)
	}

	return workspaceDevicesSecretHasEntries(session, secret), nil
}

// NOTICE: The manifest.json key and {"devices":[...]} shape must match
// workspaceDeviceManifest in internal/controllers/devices/device_runtime.go.
func workspaceDevicesSecretHasEntries(session reconcilex.Session, secret *corev1.Secret) bool {
	var manifest struct {
		Devices []json.RawMessage `json:"devices"`
	}

	err := json.Unmarshal(secret.Data[deviceobj.WorkspaceDevicesManifestKey], &manifest)
	if err != nil {
		logf.FromContext(session).V(1).Info("Failed to parse Workspace devices manifest", "secret", secret.Name, "error", err)

		return false
	}

	return len(manifest.Devices) > 0
}

// StampAdoptedTopology stamps expectedTopology onto a newly claimed warm Pod
// and clears its pending-topology annotation.
func (ws *Workspace) StampAdoptedTopology(session reconcilex.Session, expectedTopology string) error {
	if ws.Pod == nil || ws.Pod.Annotations[WarmPoolAdoptedTopologyPendingAnnotation] != WarmPoolTopologyPendingValue {
		return nil
	}

	before := ws.Pod.DeepCopy()
	if ws.Pod.Annotations == nil {
		ws.Pod.Annotations = map[string]string{}
	}

	ws.Pod.Annotations[workspaceobj.WorkspaceTopologyAnnotation] = expectedTopology
	delete(ws.Pod.Annotations, WarmPoolAdoptedTopologyPendingAnnotation)

	err := runtimepods.PatchWithOptimisticLock(session, before, ws.Pod)
	if err != nil {
		return fmt.Errorf("stamp adopted warm Pod topology: %w", err)
	}

	return nil
}

// SyncPodMetadata patches mutable Pod labels and annotations from
// spec.podMetadata when they differ from the running Pod.
func (ws *Workspace) SyncPodMetadata(session reconcilex.Session) error {
	if ws.Pod == nil {
		return nil
	}

	before := ws.Pod.DeepCopy()
	if !workspaceobj.ApplyWorkspacePodMetadata(ws.Pod, ws.Raw.Spec.PodMetadata) {
		return nil
	}

	err := runtimepods.PatchWithOptimisticLock(session, before, ws.Pod)
	if err != nil {
		return fmt.Errorf("update Workspace runtime Pod metadata: %w", err)
	}

	logf.FromContext(session).Info("Updated Workspace runtime Pod metadata", "name", ws.Pod.Name)

	return nil
}

// SyncPodResources applies in-place CPU/memory resize updates and updates
// resource/config-outdated observations onto ws.Plan.
func (ws *Workspace) SyncPodResources(session reconcilex.Session) error {
	allocated, resizeCond, err := workspaceobj.SyncPodResources(session, ws.Pod, ws.Plan.GPUPlan.Resources)
	if err != nil {
		return err
	}

	ws.Plan.AllocatedResources = allocated
	ws.Plan.ResourcesResizing = resizeCond
	ws.Plan.ResourcesResizingChecked = true
	ws.Plan.ManagerConfigOutdated = workspaceobj.PodRuntimeConfigOutdated(ws.Pod, ws.Plan.ManagerConfig.RuntimeConfigHash)

	return nil
}

// DeletePod deletes ws.Pod with a UID precondition.
func (ws *Workspace) DeletePod(session reconcilex.Session) error {
	if ws.Pod == nil {
		return nil
	}

	return runtimepods.Delete(session, ws.Pod)
}

// MoveToDesiredImage moves a blank Workspace that has no runtime Pod to its
// desired image, invoking commitImage to record status.runtimeImage before the
// controller creates the Pod.
func (ws *Workspace) MoveToDesiredImage(session reconcilex.Session, commitImage func(image string) error) error {
	// An empty status.runtimeImage is recorded by the first status write.
	if !ws.Plan.ImageChangePending() || ws.Raw.Status.RuntimeImage == "" ||
		ws.Raw.Spec.DesiredState == workspacesv1alpha1.WorkspaceDesiredStateSuspended {
		return nil
	}

	pod, err := runtimepods.FindOneLiveOf(session, ws.Raw)
	if err != nil {
		return fmt.Errorf("get Workspace runtime Pod before an image change: %w", err)
	}
	if pod != nil {
		return nil
	}

	previous := ws.Raw.Status.RuntimeImage

	if commitImage != nil {
		err = commitImage(ws.Plan.DesiredImage)
		if err != nil {
			return fmt.Errorf("record Workspace runtime image: %w", err)
		}
	}

	logf.FromContext(session).Info("Changed Workspace runtime image", "previous", previous, "image", ws.Plan.DesiredImage)
	ws.Plan.Image = ws.Plan.DesiredImage

	return nil
}

func conditionRejection(reason, message string, requeueAfter time.Duration) error {
	if requeueAfter > 0 {
		return reconcilex.RetryableRejection(reason, message, requeueAfter)
	}

	return reconcilex.PermanentRejection(reason, message)
}
