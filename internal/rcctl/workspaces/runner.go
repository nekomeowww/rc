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
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	worktreeobj "github.com/nekomeowww/rc/internal/objects/repositories/worktree"
	"github.com/nekomeowww/rc/pkg/k8s/k8sutils"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

type MountRequest struct {
	Name      string
	MountName string
	Path      string
	ReadOnly  bool
}

type RunRequest struct {
	OS               corev1.OSName
	NodeSelector     map[string]string
	Tolerations      []corev1.Toleration
	Namespace        string
	Workspace        string
	DefaultWorkspace string
	Create           bool
	// RetentionPolicy overrides the creation default: named runs retain and
	// unnamed runs expire after their processes exit. CLI aliases are resolved
	// before this request reaches the runner.
	RetentionPolicy              workspacesv1alpha1.WorkspaceRetentionPolicy
	IdleTimeout                  *metav1.Duration
	MaxRunDuration               *metav1.Duration
	DeleteAfterSuspended         *metav1.Duration
	Name                         string
	Environment                  string
	DefaultEnvironment           string
	Repositories                 []MountRequest
	Worktrees                    []MountRequest
	AgentCredentialRefs          []string
	CredentialRefs               []string
	Storage                      *workspacesv1alpha1.PersistentStorageSpec
	Image                        string
	Resources                    corev1.ResourceRequirements
	GPU                          *workspacesv1alpha1.WorkspaceGPU
	ServiceAccountName           string
	AutomountServiceAccountToken *bool
	// PodMetadata, PriorityClassName, RuntimeClassName, and ResourceClaims
	// apply only to a new Workspace.
	PodMetadata       *workspacesv1alpha1.WorkspacePodMetadata
	PriorityClassName string
	RuntimeClassName  *string
	ResourceClaims    []corev1.PodResourceClaim
	NamePrefix        string
	Env               []corev1.EnvVar
}

type RunTarget struct {
	Workspace *workspacesv1alpha1.Workspace
	Created   bool
}

type Runner struct {
	Client        client.Client
	NameGenerator func(string) string
}

func (runner *Runner) Prepare(ctx context.Context, request RunRequest) (RunTarget, error) {
	if request.RetentionPolicy != "" && request.RetentionPolicy != workspacesv1alpha1.WorkspaceRetentionPolicyRetain && request.RetentionPolicy != workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit {
		return RunTarget{}, fmt.Errorf("unsupported Workspace retention policy %q", request.RetentionPolicy)
	}

	if request.Create && request.Workspace != "" {
		return RunTarget{}, errors.New("workspace selection and creation are mutually exclusive")
	}

	if request.Create {
		return runner.createTarget(ctx, request)
	}

	workspaceName := request.Workspace
	if workspaceName == "" {
		workspaceName = request.DefaultWorkspace
	}

	if workspaceName != "" { //nolint:nestif // legacy multi-step branch
		workspace := new(workspacesv1alpha1.Workspace)

		key := client.ObjectKey{Name: workspaceName, Namespace: request.Namespace}

		err := runner.Client.Get(ctx, key, workspace)
		if err != nil {
			if apierrors.IsNotFound(err) {
				return RunTarget{}, fmt.Errorf("workspace %q does not exist", workspaceName)
			}

			return RunTarget{}, fmt.Errorf("get Workspace %q: %w", workspaceName, err)
		}

		if !workspace.DeletionTimestamp.IsZero() {
			return RunTarget{}, fmt.Errorf("workspace %q is being deleted", workspace.Name)
		}

		if workspace.Spec.IsTemporary() {
			return RunTarget{}, fmt.Errorf("workspace %q is temporary and cannot be selected for another run", workspaceName)
		}

		if ready := meta.FindStatusCondition(workspace.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady); ready == nil || ready.Status != metav1.ConditionTrue {
			if ready != nil && ready.Reason != "" {
				return RunTarget{}, fmt.Errorf("workspace %q is not Ready: %s: %s", workspaceName, ready.Reason, ready.Message)
			}

			return RunTarget{}, fmt.Errorf("workspace %q is not Ready", workspaceName)
		}

		err = runner.validateExistingTarget(ctx, workspace, request)
		if err != nil {
			return RunTarget{}, err
		}

		return RunTarget{Workspace: workspace}, nil
	}

	return RunTarget{}, errors.New("select an existing Workspace with exec or create one with run")
}

func (runner *Runner) validateExistingTarget(ctx context.Context, workspace *workspacesv1alpha1.Workspace, request RunRequest) error {
	if request.OS != "" && request.OS != workspace.Spec.OS && (request.OS != corev1.Linux || workspace.Spec.OS != "") {
		return fmt.Errorf("workspace %q has a different runtime OS", workspace.Name)
	}

	if request.Environment != "" {
		if !lo.ContainsBy(workspace.Spec.Environments, func(entry workspacesv1alpha1.WorkspaceEnvironmentReference) bool {
			return entry.Name == request.Environment
		}) {
			return fmt.Errorf("workspace %q does not use WorkspaceEnvironment %q", workspace.Name, request.Environment)
		}
	}

	for _, requirement := range request.Repositories {
		found := false

		for _, mount := range workspace.Spec.Mounts {
			if mount.RepositoryRef != nil && mount.RepositoryRef.Name == requirement.Name {
				found = true
				break
			}

			if mount.WorktreeRef == nil {
				continue
			}

			worktree := new(repositoriesv1alpha1.Worktree)

			key := client.ObjectKey{Name: mount.WorktreeRef.Name, Namespace: workspace.Namespace}

			err := runner.Client.Get(ctx, key, worktree)
			if err != nil {
				return fmt.Errorf("get Workspace mounted Worktree %q: %w", mount.WorktreeRef.Name, err)
			}

			if worktree.Spec.RepositoryRef.Name == requirement.Name {
				found = true
				break
			}
		}

		if !found {
			return fmt.Errorf("workspace %q does not have a mount derived from Repository %q", workspace.Name, requirement.Name)
		}
	}

	for _, requirement := range request.Worktrees {
		found := false

		for _, mount := range workspace.Spec.Mounts {
			if mount.WorktreeRef != nil && mount.WorktreeRef.Name == requirement.Name {
				found = true
				break
			}
		}

		if !found {
			return fmt.Errorf("workspace %q does not mount Worktree %q", workspace.Name, requirement.Name)
		}
	}

	for _, requirement := range request.AgentCredentialRefs {
		if !containsLocalReference(workspace.Spec.AgentCredentialRefs, requirement) {
			return fmt.Errorf("workspace %q does not reference AgentCredential %q", workspace.Name, requirement)
		}
	}

	for _, requirement := range request.CredentialRefs {
		if !containsLocalReference(workspace.Spec.CredentialRefs, requirement) {
			return fmt.Errorf("workspace %q does not reference Credential %q", workspace.Name, requirement)
		}
	}

	for name, required := range request.Resources.Limits {
		available, exists := workspace.Spec.Resources.Limits[name]
		if !exists {
			available, exists = workspace.Spec.Resources.Requests[name]
		}

		if !exists || available.Cmp(required) < 0 {
			return fmt.Errorf("workspace %q does not provide requested resource %s=%s", workspace.Name, name, required.String())
		}
	}

	if request.GPU != nil {
		return validateGPURequirement(workspace, *request.GPU)
	}

	return nil
}

// validateGPURequirement rejects a Workspace whose spec.gpu provides less
// than required in any field.
func validateGPURequirement(workspace *workspacesv1alpha1.Workspace, required workspacesv1alpha1.WorkspaceGPU) error {
	available := workspace.Spec.GPU
	if available == nil {
		available = new(workspacesv1alpha1.WorkspaceGPU)
	}

	if required.Count > available.Count {
		return fmt.Errorf("workspace %q does not provide requested GPU count %d", workspace.Name, required.Count)
	}

	if required.Memory != nil && (available.Memory == nil || available.Memory.Cmp(*required.Memory) < 0) {
		return fmt.Errorf("workspace %q does not provide requested GPU memory %s", workspace.Name, required.Memory.String())
	}

	if required.Cores != nil && *required.Cores > 0 && (available.Cores == nil || *available.Cores < *required.Cores) {
		return fmt.Errorf("workspace %q does not provide requested GPU cores %d", workspace.Name, *required.Cores)
	}

	return nil
}

func containsLocalReference(references []workspacesv1alpha1.LocalReference, name string) bool {
	for _, reference := range references {
		if reference.Name == name {
			return true
		}
	}

	return false
}

func (runner *Runner) workspaceName(request RunRequest) string {
	if request.Name != "" {
		return request.Name
	}

	prefix := request.NamePrefix
	if prefix == "" {
		prefix = "workspace"
	}

	nameGenerator := runner.NameGenerator
	if nameGenerator == nil {
		nameGenerator = GenerateSortableName
	}

	return nameGenerator(prefix)
}

//nolint:nonamedreturns // returnedErr is checked in defer cleanup
func (runner *Runner) createTarget(ctx context.Context, request RunRequest) (target RunTarget, returnedErr error) {
	workspaceName := runner.workspaceName(request)

	environmentName := request.Environment
	if environmentName == "" {
		environmentName = request.DefaultEnvironment
	}

	if environmentName == "" && request.Storage == nil {
		request.Storage = &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("20Gi")}
	}

	if environmentName != "" {
		environment := new(workspacesv1alpha1.WorkspaceEnvironment)

		key := client.ObjectKey{Name: environmentName, Namespace: request.Namespace}

		err := runner.Client.Get(ctx, key, environment)
		if err != nil {
			return RunTarget{}, fmt.Errorf("get WorkspaceEnvironment %q: %w", environmentName, err)
		}

		if !meta.IsStatusConditionTrue(environment.Status.Conditions, workspacesv1alpha1.WorkspaceEnvironmentConditionReady) {
			return RunTarget{}, fmt.Errorf("workspace environment %q is not Ready", environmentName)
		}

		if request.OS == "" {
			request.OS = environment.Spec.OS
		}

		if len(request.NodeSelector) == 0 {
			request.NodeSelector = environment.Spec.NodeSelector
		}

		if len(request.Tolerations) == 0 {
			request.Tolerations = environment.Spec.Tolerations
		}
	}

	mounts := make([]workspacesv1alpha1.WorkspaceMount, 0, len(request.Repositories)+len(request.Worktrees))
	mountNames := make(map[string]struct{})
	generatedWorktrees := make([]*repositoriesv1alpha1.Worktree, 0, len(request.Repositories))
	createdWorktrees := make([]*repositoriesv1alpha1.Worktree, 0, len(request.Repositories))

	var createdWorkspace *workspacesv1alpha1.Workspace

	defer func() {
		returnedErr = runner.rollbackTarget(ctx, createdWorkspace, createdWorktrees, returnedErr)
	}()

	for _, source := range request.Repositories {
		repository := new(repositoriesv1alpha1.Repository)

		key := client.ObjectKey{Name: source.Name, Namespace: request.Namespace}

		err := runner.Client.Get(ctx, key, repository)
		if err != nil {
			return RunTarget{}, fmt.Errorf("get Repository %q: %w", source.Name, err)
		}

		if !meta.IsStatusConditionTrue(repository.Status.Conditions, repositoriesv1alpha1.RepositoryConditionStorageReady) {
			return RunTarget{}, fmt.Errorf("repository %q is not Ready", source.Name)
		}

		mountName, mountPath, err := normalizedMount(source)
		if err != nil {
			return RunTarget{}, err
		}

		if _, exists := mountNames[mountName]; exists {
			return RunTarget{}, fmt.Errorf("mount name %q is selected more than once", mountName)
		}

		mountNames[mountName] = struct{}{}
		worktreeName := boundedDNSName(workspaceName + "-" + mountName)
		worktree := &repositoriesv1alpha1.Worktree{
			Name: worktreeName, Namespace: request.Namespace,
			Spec: repositoriesv1alpha1.WorktreeSpec{
				RepositoryRef: repositoriesv1alpha1.RepositoryReference{Name: repository.Name},
				Branch:        "rc/" + workspaceName + "/" + mountName,
			},
		}
		generatedWorktrees = append(generatedWorktrees, worktree)
		mounts = append(mounts, workspacesv1alpha1.WorkspaceMount{
			Name: mountName, Path: mountPath, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name},
		})
	}

	for _, source := range request.Worktrees {
		worktree := new(repositoriesv1alpha1.Worktree)

		key := client.ObjectKey{Name: source.Name, Namespace: request.Namespace}

		err := runner.Client.Get(ctx, key, worktree)
		if err != nil {
			return RunTarget{}, fmt.Errorf("get Worktree %q: %w", source.Name, err)
		}

		if worktreeobj.MountsClosed(worktree) {
			return RunTarget{}, fmt.Errorf("worktree %q is being deleted", worktree.Name)
		}

		if !meta.IsStatusConditionTrue(worktree.Status.Conditions, repositoriesv1alpha1.WorktreeConditionReady) {
			return RunTarget{}, fmt.Errorf("worktree %q is not Ready", source.Name)
		}

		mountName, mountPath, err := normalizedMount(source)
		if err != nil {
			return RunTarget{}, err
		}

		if _, exists := mountNames[mountName]; exists {
			return RunTarget{}, fmt.Errorf("mount name %q is selected more than once", mountName)
		}

		mountNames[mountName] = struct{}{}

		mounts = append(mounts, workspacesv1alpha1.WorkspaceMount{
			Name: mountName, Path: mountPath, WorktreeRef: &workspacesv1alpha1.LocalReference{Name: worktree.Name}, ReadOnly: source.ReadOnly,
		})
	}

	workspace := &workspacesv1alpha1.Workspace{
		Name: workspaceName, Namespace: request.Namespace,
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState:                 workspacesv1alpha1.WorkspaceDesiredStateRunning,
			OS:                           request.OS,
			NodeSelector:                 request.NodeSelector,
			Tolerations:                  request.Tolerations,
			Image:                        request.Image,
			Storage:                      request.Storage,
			Mounts:                       mounts,
			Resources:                    request.Resources,
			GPU:                          request.GPU,
			ResourceClaims:               k8sutils.DeepCopySlice(request.ResourceClaims),
			RuntimeClassName:             cloneStringPtr(request.RuntimeClassName),
			ServiceAccountName:           request.ServiceAccountName,
			AutomountServiceAccountToken: request.AutomountServiceAccountToken,
			PodMetadata:                  request.PodMetadata.DeepCopy(),
			PriorityClassName:            request.PriorityClassName,
			RetentionPolicy:              request.RetentionPolicy,
			IdleTimeout:                  request.IdleTimeout,
			MaxRunDuration:               request.MaxRunDuration,
			DeleteAfterSuspended:         request.DeleteAfterSuspended,
			Env:                          append([]corev1.EnvVar(nil), request.Env...),
		},
	}
	if workspace.Spec.RetentionPolicy == "" {
		workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyRetain
		if request.Name == "" {
			workspace.Spec.RetentionPolicy = workspacesv1alpha1.WorkspaceRetentionPolicyDeleteAfterProcessesExit
		}
	}

	if environmentName != "" {
		workspace.Spec.Environments = []workspacesv1alpha1.WorkspaceEnvironmentReference{{Name: environmentName}}
	}

	for _, name := range request.AgentCredentialRefs {
		workspace.Spec.AgentCredentialRefs = append(workspace.Spec.AgentCredentialRefs, workspacesv1alpha1.LocalReference{Name: name})
	}

	for _, name := range request.CredentialRefs {
		workspace.Spec.CredentialRefs = append(workspace.Spec.CredentialRefs, workspacesv1alpha1.LocalReference{Name: name})
	}

	err := runner.preflightTarget(ctx, workspace, generatedWorktrees)
	if err != nil {
		return RunTarget{}, err
	}

	err = runner.Client.Create(ctx, workspace)
	if err != nil {
		return RunTarget{}, fmt.Errorf("create Workspace %q: %w", workspace.Name, err)
	}

	createdWorkspace = workspace

	for _, worktree := range generatedWorktrees {
		worktreeobj.InitializeGenerated(workspace, worktree)

		err := runner.Client.Create(ctx, worktree)
		if err != nil {
			return RunTarget{}, fmt.Errorf("create generated Worktree %q: %w", worktree.Name, err)
		}

		createdWorktrees = append(createdWorktrees, worktree)
	}

	return RunTarget{Workspace: workspace, Created: true}, nil
}

// preflightTarget checks all intended volumes before creating any part of a
// runtime, so an occupied generated Worktree claim cannot leave a Workspace.
func (runner *Runner) preflightTarget(ctx context.Context, workspace *workspacesv1alpha1.Workspace, targets []*repositoriesv1alpha1.Worktree) error {
	if workspace.Spec.OS != podspec.Darwin && !podspec.IsHyperVVMPlacement(workspace.Spec.OS, workspace.Spec.NodeSelector, workspace.Spec.Tolerations) {
		err := volumeclaim.Preflight(ctx, runner.Client, workspace, volumeclaim.WorkspaceHome, 0)
		if err != nil {
			return err
		}
	}

	for _, worktree := range targets {
		err := volumeclaim.Preflight(ctx, runner.Client, worktree, volumeclaim.Worktree, 0)
		if err != nil {
			return err
		}
	}

	return nil
}

func (runner *Runner) rollbackTarget(ctx context.Context, workspace *workspacesv1alpha1.Workspace, targets []*repositoriesv1alpha1.Worktree, cause error) error {
	if cause == nil {
		return nil
	}

	cleanupContext := context.WithoutCancel(ctx)
	if workspace != nil {
		err := runner.Client.Delete(cleanupContext, workspace)
		if err != nil && !apierrors.IsNotFound(err) {
			cause = errors.Join(cause, fmt.Errorf("delete Workspace %q after preparation failed: %w", workspace.Name, err))
		}
	}

	for _, worktree := range targets {
		err := runner.Client.Delete(cleanupContext, worktree)
		if err != nil && !apierrors.IsNotFound(err) {
			cause = errors.Join(cause, fmt.Errorf("delete generated Worktree %q after preparation failed: %w", worktree.Name, err))
		}
	}

	return cause
}

func normalizedMount(source MountRequest) (string, string, error) {
	mountName := source.MountName
	if mountName == "" {
		mountName = source.Name
		if slash := strings.LastIndex(mountName, "/"); slash >= 0 {
			mountName = mountName[slash+1:]
		}
	}

	mountPath := source.Path
	if mountPath == "" {
		mountPath = mountName
	}

	if mountName == "" || mountPath == "" {
		return "", "", errors.New("mount name and path cannot be empty")
	}

	return mountName, mountPath, nil
}

func GenerateSortableName(prefix string) string {
	random := make([]byte, 4)

	_, err := rand.Read(random)
	if err != nil {
		panic(fmt.Sprintf("read cryptographic randomness: %v", err))
	}

	timestamp := strconv.FormatInt(time.Now().UTC().UnixMilli(), 36)

	return boundedDNSName(strings.ToLower(prefix) + "-" + timestamp + hex.EncodeToString(random))
}

func boundedDNSName(name string) string {
	name = strings.Trim(name, "-")
	if len(name) <= 63 {
		return name
	}

	return strings.TrimRight(name[:63], "-")
}

func cloneStringPtr(value *string) *string {
	if value == nil {
		return nil
	}

	return ptr.To(*value)
}
