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
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/rckube"
	"github.com/nekomeowww/rc/internal/rcplatform"
)

const (
	reasonSetupNotFound             = "SetupNotFound"
	reasonSetupNotReady             = "SetupNotReady"
	reasonDuplicateSetup            = "DuplicateSetup"
	reasonSetupMountPathConflict    = "SetupMountPathConflict"
	reasonSetupRevisionMismatch     = "SetupRevisionMismatch"
	reasonSetupPlatformIncompatible = "SetupPlatformIncompatible"
	reasonSetupEnvConflict          = "SetupEnvConflict"

	workspaceLibcMetadataKey = "rc.ayaka.io/libc"
	defaultLinuxLibc         = "glibc"
)

// resolveWorkspaceSetups resolves ordered Workspace.Spec.Setups references,
// checks OS/arch/libc compatibility and fail-closed env conflicts, and records
// ImageVolume mounts plus merged runtime activation metadata on resolved.
func (r *WorkspaceReconciler) resolveWorkspaceSetups(ctx context.Context, workspace *workspacesv1alpha1.Workspace, resolved *resolvedWorkspace) (string, string, error) {
	if len(workspace.Spec.Setups) == 0 {
		return "", "", nil
	}
	if resolved.runtime.OS() == rcplatform.Darwin {
		return reasonSetupPlatformIncompatible, "Darwin Workspaces do not support ImageVolume WorkspaceSetups", nil
	}

	targetOS := resolved.runtime.OS()
	targetArch := workspaceTargetArch(workspace)
	targetLibc := workspaceTargetLibc(workspace, targetOS)

	seenNames := make(map[string]struct{}, len(workspace.Spec.Setups))
	seenMountPaths := make(map[string]string, len(workspace.Spec.Setups))
	envOwners := make(map[string]string)
	mergedEnv := make(map[string]string)
	var pathPrepends []string
	var jupyterPaths []string
	var shellHooks []string

	pins := setupPlatformPins{
		targetArch: targetArch,
		targetLibc: targetLibc,
	}

	resolvedSetups := make([]workspacesv1alpha1.ResolvedWorkspaceSetup, 0, len(workspace.Spec.Setups))
	setupMounts := make([]rcplatform.WorkspaceSetupMount, 0, len(workspace.Spec.Setups))

	for _, ref := range workspace.Spec.Setups {
		if _, exists := seenNames[ref.Name]; exists {
			return reasonDuplicateSetup, fmt.Sprintf("WorkspaceSetup %s is referenced more than once", ref.Name), nil
		}
		seenNames[ref.Name] = struct{}{}

		setup := new(workspacesv1alpha1.WorkspaceSetup)
		key := types.NamespacedName{Name: ref.Name, Namespace: workspace.Namespace}
		if err := r.Get(ctx, key, setup); err != nil {
			if errors.IsNotFound(err) {
				return reasonSetupNotFound, fmt.Sprintf("Referenced WorkspaceSetup %s does not exist", ref.Name), nil
			}
			return "", "", fmt.Errorf("get WorkspaceSetup %s: %w", ref.Name, err)
		}

		if reason, message := validateWorkspaceSetupSpec(setup); reason != "" {
			return reason, message, nil
		}
		ready := meta.FindStatusCondition(setup.Status.Conditions, workspacesv1alpha1.WorkspaceSetupConditionReady)
		if ready == nil || ready.Status != metav1.ConditionTrue {
			return reasonSetupNotReady, fmt.Sprintf("Referenced WorkspaceSetup %s is not ready", setup.Name), nil
		}

		revision := setup.Spec.EffectiveRevision()
		if ref.Revision != nil && *ref.Revision != revision {
			return reasonSetupRevisionMismatch, fmt.Sprintf("WorkspaceSetup %s is at revision %d, but Workspace pins revision %d", setup.Name, revision, *ref.Revision), nil
		}

		setupOS := setup.Spec.EffectiveOS()
		if setupOS != targetOS {
			return reasonSetupPlatformIncompatible, fmt.Sprintf("WorkspaceSetup %s targets OS %s, which is incompatible with Workspace OS %s", setup.Name, setupOS, targetOS), nil
		}
		if message := pins.admit(setup); message != "" {
			return reasonSetupPlatformIncompatible, message, nil
		}

		mountPath, reason, message := setupMountPath(setup, ref)
		if reason != "" {
			return reason, message, nil
		}
		cleanMountPath := path.Clean(mountPath)
		if owner, exists := seenMountPaths[cleanMountPath]; exists {
			return reasonSetupMountPathConflict, fmt.Sprintf("WorkspaceSetup %s mountPath %s conflicts with WorkspaceSetup %s", setup.Name, cleanMountPath, owner), nil
		}
		seenMountPaths[cleanMountPath] = setup.Name

		cleanSubPath := ""
		if setup.Spec.SubPath != "" {
			cleanSubPath = path.Clean(setup.Spec.SubPath)
		}

		if setup.Spec.Activation != nil {
			envKeys := make([]string, 0, len(setup.Spec.Activation.Env))
			for envKey := range setup.Spec.Activation.Env {
				envKeys = append(envKeys, envKey)
			}
			slices.Sort(envKeys)
			for _, envKey := range envKeys {
				value := setup.Spec.Activation.Env[envKey]
				if previousValue, exists := mergedEnv[envKey]; exists && previousValue != value {
					if !ref.AllowEnvOverride {
						return reasonSetupEnvConflict, fmt.Sprintf("WorkspaceSetup %s defines %s=%q, conflicting with WorkspaceSetup %s (%q); set allowEnvOverride to choose precedence", setup.Name, envKey, value, envOwners[envKey], previousValue), nil
					}
				}
				mergedEnv[envKey] = value
				envOwners[envKey] = setup.Name
			}

			pathPrepends = append(pathPrepends, setup.Spec.Activation.PathPrepend...)
			if setup.Spec.Activation.JupyterPath != "" {
				jupyterPaths = append(jupyterPaths, path.Clean(setup.Spec.Activation.JupyterPath))
			}
			if setup.Spec.Activation.ShellHookPath != "" {
				shellHooks = append(shellHooks, path.Clean(setup.Spec.Activation.ShellHookPath))
			}
		}

		resolvedSetups = append(resolvedSetups, workspacesv1alpha1.ResolvedWorkspaceSetup{
			Name:      setup.Name,
			Revision:  revision,
			Image:     setup.Spec.Image,
			MountPath: cleanMountPath,
			SubPath:   cleanSubPath,
		})
		setupMounts = append(setupMounts, rcplatform.WorkspaceSetupMount{
			Name:      setup.Name,
			Image:     setup.Spec.Image,
			MountPath: cleanMountPath,
			SubPath:   cleanSubPath,
		})
	}

	if len(jupyterPaths) > 0 {
		mergedEnv["JUPYTER_PATH"] = appendColonPath(mergedEnv["JUPYTER_PATH"], jupyterPaths)
	}

	resolved.resolvedSetups = resolvedSetups
	resolved.setupMounts = setupMounts
	if len(mergedEnv) > 0 || len(pathPrepends) > 0 || len(shellHooks) > 0 {
		resolved.setupActivation = &rckube.RuntimeActivation{
			Env:         mergedEnv,
			PathPrepend: pathPrepends,
			ShellHooks:  shellHooks,
		}
	}

	return "", "", nil
}

// setupPlatformPins tracks the architecture and libc pinned by the Workspace
// and by earlier WorkspaceSetups so later setups cannot disagree with them.
type setupPlatformPins struct {
	targetArch string
	targetLibc string

	arch      string
	archOwner string
	libc      string
	libcOwner string
}

// admit checks setup against the Workspace target and earlier setups, records
// its pins, and returns a non-empty message when the setup is incompatible.
func (p *setupPlatformPins) admit(setup *workspacesv1alpha1.WorkspaceSetup) string {
	if arch := setup.Spec.Platform.Arch; arch != "" {
		if p.targetArch != "" && arch != p.targetArch {
			return fmt.Sprintf("WorkspaceSetup %s targets architecture %s, which is incompatible with Workspace architecture %s", setup.Name, arch, p.targetArch)
		}
		if p.arch != "" && arch != p.arch {
			return fmt.Sprintf("WorkspaceSetup %s targets architecture %s, conflicting with WorkspaceSetup %s (%s)", setup.Name, arch, p.archOwner, p.arch)
		}
		p.arch = arch
		p.archOwner = setup.Name
	}
	if libc := setup.Spec.Platform.Libc; libc != "" {
		if p.targetLibc != "" && libc != p.targetLibc {
			return fmt.Sprintf("WorkspaceSetup %s requires libc %s, which is incompatible with Workspace libc %s", setup.Name, libc, p.targetLibc)
		}
		if p.libc != "" && libc != p.libc {
			return fmt.Sprintf("WorkspaceSetup %s requires libc %s, conflicting with WorkspaceSetup %s (%s)", setup.Name, libc, p.libcOwner, p.libc)
		}
		p.libc = libc
		p.libcOwner = setup.Name
	}

	return ""
}

func workspaceTargetArch(workspace *workspacesv1alpha1.Workspace) string {
	if workspace.Spec.NodeSelector == nil {
		return ""
	}
	if arch := workspace.Spec.NodeSelector[corev1.LabelArchStable]; arch != "" {
		return arch
	}

	return workspace.Spec.NodeSelector["beta.kubernetes.io/arch"]
}

func workspaceTargetLibc(workspace *workspacesv1alpha1.Workspace, targetOS corev1.OSName) string {
	if workspace.Spec.NodeSelector != nil {
		if libc := workspace.Spec.NodeSelector[workspaceLibcMetadataKey]; libc != "" {
			return libc
		}
	}
	if workspace.Labels != nil {
		if libc := workspace.Labels[workspaceLibcMetadataKey]; libc != "" {
			return libc
		}
	}
	if workspace.Annotations != nil {
		if libc := workspace.Annotations[workspaceLibcMetadataKey]; libc != "" {
			return libc
		}
	}
	// NOTICE: libc belongs to the runtime image, which rc does not inspect, so a
	// Linux Workspace counts as glibc unless it sets rc.ayaka.io/libc. A musl
	// image (for example Alpine) must set it, or glibc setups are admitted into
	// a runtime they cannot run in.
	if targetOS == corev1.Linux {
		return defaultLinuxLibc
	}

	return ""
}

func appendColonPath(existing string, additions []string) string {
	seen := make(map[string]struct{}, len(additions)+2)
	parts := make([]string, 0, len(additions)+2)
	for entry := range strings.SplitSeq(existing, ":") {
		if entry == "" {
			continue
		}
		if _, exists := seen[entry]; exists {
			continue
		}
		seen[entry] = struct{}{}
		parts = append(parts, entry)
	}
	for _, entry := range additions {
		if entry == "" {
			continue
		}
		if _, exists := seen[entry]; exists {
			continue
		}
		seen[entry] = struct{}{}
		parts = append(parts, entry)
	}

	return strings.Join(parts, ":")
}

// setupMountPath returns where a Workspace mounts setup: its own mount path,
// or the reference's override. Activation (PATH entries, tool homes,
// environment prefixes) names absolute paths under the mount path the setup
// was built at, which do not exist anywhere else, so a setup with activation
// cannot be moved.
func setupMountPath(setup *workspacesv1alpha1.WorkspaceSetup, ref workspacesv1alpha1.WorkspaceSetupRef) (string, string, string) {
	mountPath := setup.Spec.EffectiveMountPath(setup.Name)
	if ref.MountPath == "" {
		return mountPath, "", ""
	}
	if !isValidAbsoluteSetupPath(ref.MountPath) {
		return "", reasonInvalidSetupSpec, fmt.Sprintf(
			"WorkspaceSetup %s mountPath override %q must be an absolute path without '..'",
			setup.Name,
			ref.MountPath,
		)
	}
	if setup.Spec.Activation != nil && path.Clean(ref.MountPath) != path.Clean(mountPath) {
		return "", reasonInvalidSetupSpec, fmt.Sprintf(
			"WorkspaceSetup %s activates paths under its mountPath %s and cannot be mounted at %s",
			setup.Name,
			path.Clean(mountPath),
			path.Clean(ref.MountPath),
		)
	}

	return ref.MountPath, "", ""
}
