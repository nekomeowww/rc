package workspaces

import (
	"crypto/sha256"
	"encoding/hex"
	stderrors "errors"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"

	rcmetadata "github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	archiveobj "github.com/nekomeowww/rc/internal/objects/workspaces/archive"
	"github.com/nekomeowww/rc/pkg/k8s/holdset"
)

const (
	HotMountHelperLabel          = rcmetadata.LabelHotMountHelper
	hotMountCleanupLabel         = rcmetadata.LabelHotMountCleanup
	HotMountSignatureAnnotation  = rcmetadata.AnnotationHotMountSignature
	HotMountRuntimeUIDAnnotation = rcmetadata.AnnotationHotMountRuntimeUID
	hotMountHostBase             = "/var/lib/rc/hot-mounts"
	HotMountLabelValue           = "true"
	hotMountShell                = "/bin/sh"
	HotMountVisibleEnv           = "HOT_VISIBLE"
	HotMountRootEnv              = "HOT_ROOT"
	hotMountVisibleVolume        = "visible"
	hotMountRootsVolume          = "roots"
)

const hotMountScript = `set -eu
visible_mounted=false
root_mounted=false
cleanup() {
  status=$?
  trap - EXIT
  if [ "$visible_mounted" = true ]; then
    umount "$HOT_VISIBLE" || status=1
  fi
  if [ "$root_mounted" = true ]; then
    umount "$HOT_ROOT" || status=1
  fi
  rmdir "$HOT_VISIBLE" 2>/dev/null || :
  if [ -n "$HOT_SUBPATH" ]; then
    rmdir "$HOT_ROOT" 2>/dev/null || :
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 0' TERM INT
if mountpoint -q "$HOT_VISIBLE"; then
  echo 'Hot Worktree target is already mounted' >&2
  exit 1
fi
mkdir -p -- "$HOT_VISIBLE"
if [ -n "$HOT_SUBPATH" ]; then
  if mountpoint -q "$HOT_ROOT"; then
    echo 'Hot Worktree metadata target is already mounted' >&2
    exit 1
  fi
  mkdir -p -- "$HOT_ROOT"
  mount --bind /source "$HOT_ROOT"
  root_mounted=true
  source_path="/source/$HOT_SUBPATH"
else
  source_path=/source
fi
mount --bind "$source_path" "$HOT_VISIBLE"
visible_mounted=true
if [ "$HOT_READ_ONLY" = true ]; then
  mount -o remount,bind,ro "$HOT_VISIBLE"
fi
while :; do sleep 3600 & wait "$!"; done
`

const hotMountCleanupScript = `set -eu
if mountpoint -q "$HOT_VISIBLE"; then
  umount "$HOT_VISIBLE"
fi
if mountpoint -q "$HOT_ROOT"; then
  umount "$HOT_ROOT"
fi
rmdir "$HOT_VISIBLE" 2>/dev/null || :
rmdir "$HOT_ROOT" 2>/dev/null || :
`

func hotMountHostRoot(workspace *workspacesv1alpha1.Workspace) string {
	return path.Join(hotMountHostBase, workspace.Namespace, string(workspace.UID))
}

func validateHotMountPaths(mounts []workspacesv1alpha1.WorkspaceMount) (string, string) {
	for index, mount := range mounts {
		if mount.Name == "hot-worktrees" || mount.Name == "hot-worktree-roots" {
			return "ReservedMountName", "Mount name " + mount.Name + " is reserved for hot Worktree mounts"
		}

		if mount.WorktreeRef == nil {
			continue
		}

		if path.Clean(mount.Path) != mount.Path {
			return "InvalidHotMountPath", "Hot Worktree mount " + mount.Name + " has a non-canonical path"
		}

		for otherIndex, other := range mounts {
			if index == otherIndex {
				continue
			}

			if mount.Path == other.Path || strings.HasPrefix(mount.Path, other.Path+"/") || strings.HasPrefix(other.Path, mount.Path+"/") {
				return "OverlappingMountPaths", "Mount paths " + mount.Path + " and " + other.Path + " overlap"
			}
		}
	}

	return "", ""
}

func HotMountHelperName(workspace *workspacesv1alpha1.Workspace, mount HotWorktreeMount) string {
	sum := sha256.Sum256([]byte(string(workspace.UID) + "/" + mount.Name))
	suffix := "-hot-" + hex.EncodeToString(sum[:4])
	name := strings.TrimRight(workspace.Name[:min(len(workspace.Name), 57-len(suffix))], "-")

	return name + suffix
}

func HotMountCleanupPod(workspace *workspacesv1alpha1.Workspace, helper *corev1.Pod, image string) (*corev1.Pod, error) {
	if helper.Spec.NodeName == "" || len(helper.Spec.Containers) == 0 {
		return nil, stderrors.New("hot Worktree mount Pod " + helper.Name + " has no node or container")
	}

	values := lo.SliceToMap(helper.Spec.Containers[0].Env, func(env corev1.EnvVar) (string, string) { return env.Name, env.Value })

	root := hotMountHostRoot(workspace)
	visible := values[HotMountVisibleEnv]

	metadata := values[HotMountRootEnv]

	if !strings.HasPrefix(visible, "/publish-visible/") || !strings.HasPrefix(metadata, "/publish-roots/") {
		return nil, stderrors.New("hot Worktree mount Pod " + helper.Name + " has invalid cleanup paths")
	}

	name := helper.Name + "-clean"
	kind := corev1.HostPathDirectoryOrCreate
	propagation := corev1.MountPropagationBidirectional
	privileged, automountToken := true, false
	runAsRoot := int64(0)

	return &corev1.Pod{
		Name: name, Namespace: workspace.Namespace,
		Labels: map[string]string{archiveobj.WorkspaceManagedByLabel: workspace.Name, hotMountCleanupLabel: HotMountLabelValue},
		Spec: corev1.PodSpec{
			NodeName: helper.Spec.NodeName, RestartPolicy: corev1.RestartPolicyNever,
			AutomountServiceAccountToken: &automountToken,
			Containers: []corev1.Container{{
				Name: "cleaner", Image: image, Command: []string{hotMountShell, "-c", hotMountCleanupScript},
				Env: []corev1.EnvVar{{Name: HotMountVisibleEnv, Value: visible}, {Name: HotMountRootEnv, Value: metadata}},
				SecurityContext: &corev1.SecurityContext{
					Privileged: &privileged, RunAsUser: &runAsRoot,
					SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeUnconfined},
				},
				VolumeMounts: []corev1.VolumeMount{
					{Name: hotMountVisibleVolume, MountPath: "/publish-visible", MountPropagation: &propagation},
					{Name: hotMountRootsVolume, MountPath: "/publish-roots", MountPropagation: &propagation},
				},
			}},
			Volumes: []corev1.Volume{
				{Name: hotMountVisibleVolume, HostPath: &corev1.HostPathVolumeSource{Path: path.Join(root, hotMountVisibleVolume), Type: &kind}},
				{Name: hotMountRootsVolume, HostPath: &corev1.HostPathVolumeSource{Path: path.Join(root, hotMountRootsVolume), Type: &kind}},
			},
		},
	}, nil
}

func HotMountSignature(mount HotWorktreeMount) string {
	encoded := fmt.Sprintf("%s\n%s\n%s\n%s\n%s\n%t", mount.Name, mount.Worktree, mount.Path, mount.ClaimName, mount.SubPath, mount.ReadOnly)
	sum := sha256.Sum256([]byte(encoded))

	return hex.EncodeToString(sum[:])
}

func HotMountHelperPod(workspace *workspacesv1alpha1.Workspace, runtime *corev1.Pod, mount HotWorktreeMount, image string) (*corev1.Pod, error) {
	if runtime.Spec.NodeName == "" {
		return nil, stderrors.New("workspace runtime node is unknown")
	}

	if mount.Path == "." || path.IsAbs(mount.Path) || strings.HasPrefix(mount.Path, "../") {
		return nil, fmt.Errorf("invalid hot Worktree mount path %q", mount.Path)
	}

	if mount.SubPath != "" && (path.IsAbs(mount.SubPath) || path.Clean(mount.SubPath) != mount.SubPath || strings.HasPrefix(mount.SubPath, "../")) {
		return nil, fmt.Errorf("invalid hot Worktree source path %q", mount.SubPath)
	}

	signature := HotMountSignature(mount)
	root := hotMountHostRoot(workspace)
	kind := corev1.HostPathDirectoryOrCreate
	propagation := corev1.MountPropagationBidirectional
	privileged, allowPrivilegeEscalation, runAsNonRoot := true, true, false
	automountToken := false
	runAsRoot := int64(0)
	readOnly := strconv.FormatBool(mount.ReadOnly)

	return &corev1.Pod{
		Name: HotMountHelperName(workspace, mount), Namespace: workspace.Namespace,
		Labels:      map[string]string{archiveobj.WorkspaceManagedByLabel: workspace.Name, HotMountHelperLabel: HotMountLabelValue},
		Annotations: map[string]string{HotMountSignatureAnnotation: signature, HotMountRuntimeUIDAnnotation: string(runtime.UID)},
		Spec: corev1.PodSpec{
			NodeName: runtime.Spec.NodeName, RestartPolicy: corev1.RestartPolicyNever,
			AutomountServiceAccountToken:  &automountToken,
			TerminationGracePeriodSeconds: func() *int64 { value := int64(60); return &value }(),
			Containers: []corev1.Container{{
				Name: "mounter", Image: image, Command: []string{hotMountShell, "-c", hotMountScript},
				Env: []corev1.EnvVar{
					{Name: HotMountVisibleEnv, Value: path.Join("/publish-visible", mount.Path)},
					{Name: HotMountRootEnv, Value: path.Join("/publish-roots", mount.Worktree)},
					{Name: "HOT_SUBPATH", Value: mount.SubPath},
					{Name: "HOT_READ_ONLY", Value: readOnly},
				},
				SecurityContext: &corev1.SecurityContext{
					Privileged: &privileged, AllowPrivilegeEscalation: &allowPrivilegeEscalation,
					RunAsUser: &runAsRoot, RunAsNonRoot: &runAsNonRoot,
					SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeUnconfined},
				},
				ReadinessProbe: &corev1.Probe{Exec: &corev1.ExecAction{
					Command: []string{"/usr/bin/mountpoint", "-q", path.Join("/publish-visible", mount.Path)},
				}, PeriodSeconds: 2, TimeoutSeconds: 2},
				VolumeMounts: []corev1.VolumeMount{
					{Name: "worktree", MountPath: "/source", ReadOnly: mount.ReadOnly},
					{Name: hotMountVisibleVolume, MountPath: "/publish-visible", MountPropagation: &propagation},
					{Name: hotMountRootsVolume, MountPath: "/publish-roots", MountPropagation: &propagation},
				},
			}},
			Volumes: []corev1.Volume{
				// NOTICE: keep PVC.ReadOnly=false; read-only is enforced via VolumeMount.ReadOnly and bind remount.
				{Name: "worktree", PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: mount.ClaimName, ReadOnly: false}},
				{Name: hotMountVisibleVolume, HostPath: &corev1.HostPathVolumeSource{Path: path.Join(root, hotMountVisibleVolume), Type: &kind}},
				{Name: hotMountRootsVolume, HostPath: &corev1.HostPathVolumeSource{Path: path.Join(root, hotMountRootsVolume), Type: &kind}},
			},
		},
	}, nil
}

// ReasonWorktreeInUse reports that another writer holds a Worktree this
// Workspace mounts writable. rcctl mount returns before admission, so this
// condition is where a writer conflict surfaces.
const ReasonWorktreeInUse = "WorktreeInUse"

// WorktreeModes returns the holder mode each mounted Worktree needs.
func WorktreeModes(resolved *ResolvedWorkspace) map[string]holdset.Mode {
	modes := make(map[string]holdset.Mode, len(resolved.WorktreeMounts))
	for _, worktree := range resolved.WorktreeMounts {
		modes[worktree.Name] = worktreeobj.Read
	}

	for _, claim := range resolved.WriteClaims {
		modes[claim.Worktree] = worktreeobj.Write
	}

	return modes
}
