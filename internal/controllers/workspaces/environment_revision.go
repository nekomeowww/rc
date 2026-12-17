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
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	// environmentRevisionsKept is how many of the newest revisions garbage
	// collection keeps besides the pinned ones.
	environmentRevisionsKept = 3
	// environmentReferenceIndex indexes Workspaces by the WorkspaceEnvironments
	// they list in spec.environments or pin in status.environments.
	environmentReferenceIndex = "workspaces.rc.ayaka.io/environment-references"
	// envSpecShellHookName names the shell hook of an EnvSpec's runtime in a
	// revision's activation.
	envSpecShellHookName = "envspec"
	// environmentRevisionLabel records the revision of a revision ConfigMap.
	environmentRevisionLabel = "workspaces.rc.ayaka.io/environment-revision"
	// environmentRevisionImageAnnotation records the captured image of a
	// revision ConfigMap so interrupted commits preserve it across recovery.
	environmentRevisionImageAnnotation = "workspaces.rc.ayaka.io/revision-image"
)

// environmentRevisionContent is what a revision ConfigMap stores: the EnvSpec
// and the activation derived when it was materialized, without
// spec.pathPrepend and spec.shellHooks.
type environmentRevisionContent struct {
	envSpec    []byte
	activation *workspacesv1alpha1.EnvironmentActivation
	// spec is envSpec parsed, or nil without one.
	spec *envspec.EnvSpec
	// image is the captured image recorded alongside this revision.
	image string
}

// decodeEnvironmentRevisionContent reads the content of a pending commit or a
// revision ConfigMap. The EnvSpec must parse, so a revision never stores one
// that a replay would reject.
func decodeEnvironmentRevisionContent(configMap *corev1.ConfigMap) (environmentRevisionContent, error) {
	content := environmentRevisionContent{envSpec: []byte(configMap.Data[workspacesv1alpha1.EnvironmentEnvSpecKey])}
	if len(content.envSpec) == 0 {
		return environmentRevisionContent{}, fmt.Errorf("ConfigMap %s has no %s", configMap.Name, workspacesv1alpha1.EnvironmentEnvSpecKey)
	}

	spec, err := envspec.ParseYAML(content.envSpec)
	if err != nil {
		return environmentRevisionContent{}, fmt.Errorf("ConfigMap %s: %w", configMap.Name, err)
	}

	content.spec = spec
	if data := configMap.Data[workspacesv1alpha1.EnvironmentActivationKey]; data != "" {
		content.activation = new(workspacesv1alpha1.EnvironmentActivation)

		err := json.Unmarshal([]byte(data), content.activation)
		if err != nil {
			return environmentRevisionContent{}, fmt.Errorf("ConfigMap %s: decode %s: %w", configMap.Name, workspacesv1alpha1.EnvironmentActivationKey, err)
		}
	}

	return content, nil
}

// digest is the envSpecDigest of the content's EnvSpec.
func (content environmentRevisionContent) digest() string {
	return workspacesv1alpha1.ComputeEnvSpecDigest(content.envSpec)
}

// environmentRevisionConfigMapName names the ConfigMap of one revision.
func environmentRevisionConfigMapName(environment string, revision int64) string {
	return environment + "-rev-" + strconv.FormatInt(revision, 10)
}

// composeEnvironmentActivation returns the derived activation followed by
// the runtime of the revision's EnvSpec, when it has one, and by
// spec.pathPrepend and spec.shellHooks, whose scripts it records so a
// Workspace pinned to the revision never reads a later spec.
func composeEnvironmentActivation(derived *workspacesv1alpha1.EnvironmentActivation, envSpec *envspec.EnvSpec, spec workspacesv1alpha1.WorkspaceEnvironmentSpec) *workspacesv1alpha1.EnvironmentActivation {
	activation := new(workspacesv1alpha1.EnvironmentActivation)
	if derived != nil {
		activation = derived.DeepCopy()
	}

	if envSpec != nil {
		runtime := envSpec.Runtime
		for _, name := range slices.Sorted(maps.Keys(runtime.Env)) {
			activation.Env = append(lo.Reject(activation.Env, func(variable workspacesv1alpha1.EnvironmentVariable, _ int) bool {
				return variable.Name == name
			}), workspacesv1alpha1.EnvironmentVariable{
				Name:  name,
				Value: runtime.Env[name].Value,
			})
		}

		activation.PathPrepend = append(activation.PathPrepend, runtime.PathPrepend...)
		if runtime.ShellHook != "" {
			activation.ShellHooks = append(activation.ShellHooks, workspacesv1alpha1.EnvironmentActivationShellHook{
				Name:   envSpecShellHookName,
				Script: runtime.ShellHook,
			})
		}
	}

	activation.PathPrepend = append(activation.PathPrepend, spec.PathPrepend...)
	for _, hook := range spec.ShellHooks {
		activation.ShellHooks = append(activation.ShellHooks, workspacesv1alpha1.EnvironmentActivationShellHook{
			Name:   hook.Name,
			Script: hook.Script,
		})
	}

	if len(activation.Env) == 0 && len(activation.PathPrepend) == 0 && len(activation.ShellHooks) == 0 {
		return nil
	}

	return activation
}

// validateEnvSpecRuntime rejects the parts of an EnvSpec's runtime that
// activation cannot honor, so an EnvSpec never carries a field that is
// silently ignored: a working directory, which a Workspace's processes set
// themselves, and a secret variable, which activation has no value for.
func validateEnvSpecRuntime(spec *envspec.EnvSpec) error {
	var errs []error
	if spec.Runtime.Workdir != "" {
		errs = append(errs, errors.New("runtime.workdir is not applied: a Workspace's processes choose their own working directory"))
	}

	for _, name := range slices.Sorted(maps.Keys(spec.Runtime.Env)) {
		if spec.Runtime.Env[name].Type != envspec.EnvValueTypeLiteral {
			errs = append(errs, fmt.Errorf("runtime.env.%s is a %s reference, which activation cannot resolve; use a literal value", name, spec.Runtime.Env[name].Type))
		}
	}

	return errors.Join(errs...)
}

// findEnvironmentRevision returns the status.revisions entry of revision.
func findEnvironmentRevision(status workspacesv1alpha1.WorkspaceEnvironmentStatus, revision int64) *workspacesv1alpha1.EnvironmentRevision {
	index := slices.IndexFunc(status.Revisions, func(entry workspacesv1alpha1.EnvironmentRevision) bool { return entry.Revision == revision })
	if index < 0 {
		return nil
	}

	return &status.Revisions[index]
}

// recordEnvironmentRevision adds entry to status.revisions, newest first,
// replacing an entry of the same revision.
func recordEnvironmentRevision(status *workspacesv1alpha1.WorkspaceEnvironmentStatus, entry workspacesv1alpha1.EnvironmentRevision) {
	status.Revisions = lo.Reject(status.Revisions, func(existing workspacesv1alpha1.EnvironmentRevision, _ int) bool {
		return existing.Revision == entry.Revision
	})
	status.Revisions = append(status.Revisions, entry)
	slices.SortFunc(status.Revisions, func(left, right workspacesv1alpha1.EnvironmentRevision) int {
		return cmp.Compare(right.Revision, left.Revision)
	})
}

// isBlankEnvironmentRevision reports whether entry is the blank revision 1
// that the controller creates for an Environment without an EnvSpec, which no
// commit or build filled: a commit or a build records revision 2 or later,
// and the first build of an EnvSpec Environment records its EnvSpec.
func isBlankEnvironmentRevision(entry workspacesv1alpha1.EnvironmentRevision) bool {
	return entry.Revision == 1 && entry.EnvSpecDigest == "" && entry.EnvSpecRef == nil && entry.Image == ""
}

// currentRevisionIsBlank reports whether the current revision of status is
// the blank revision.
func currentRevisionIsBlank(status workspacesv1alpha1.WorkspaceEnvironmentStatus) bool {
	if status.CurrentRevision != 1 {
		return false
	}

	entry := findEnvironmentRevision(status, 1)

	return entry == nil || isBlankEnvironmentRevision(*entry)
}

// ensureCurrentEnvironmentRevision records the current revision in
// status.revisions when it is missing, as for the blank revision that the
// controller creates first or an Environment committed before revisions were
// recorded, and repeats its activation in status.activation.
func ensureCurrentEnvironmentRevision(environment *workspacesv1alpha1.WorkspaceEnvironment) {
	status := &environment.Status
	if status.CurrentRevision == 0 || status.CurrentVolumeClaimName == "" {
		return
	}

	if findEnvironmentRevision(*status, status.CurrentRevision) == nil {
		recordEnvironmentRevision(status, workspacesv1alpha1.EnvironmentRevision{
			Revision:        status.CurrentRevision,
			VolumeClaimName: status.CurrentVolumeClaimName,
			Activation:      composeEnvironmentActivation(nil, nil, environment.Spec),
		})
	}

	status.Activation = findEnvironmentRevision(*status, status.CurrentRevision).Activation.DeepCopy()
}

// createEnvironmentRevision creates the immutable revision ConfigMap when
// content has an EnvSpec and returns the status.revisions entry of revision,
// whose content is in volumeClaimName. A ConfigMap left by an interrupted
// promotion is reused with its own content.
func (r *WorkspaceEnvironmentReconciler) createEnvironmentRevision(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	revision int64,
	volumeClaimName string,
	content environmentRevisionContent,
) (workspacesv1alpha1.EnvironmentRevision, error) {
	entry := workspacesv1alpha1.EnvironmentRevision{
		Revision:        revision,
		VolumeClaimName: volumeClaimName,
	}
	if len(content.envSpec) == 0 {
		entry.Activation = composeEnvironmentActivation(content.activation, nil, environment.Spec)
		return entry, nil
	}

	immutable := true

	configMap := &corev1.ConfigMap{
		Name:      environmentRevisionConfigMapName(environment.Name, revision),
		Namespace: environment.Namespace,
		Labels: map[string]string{
			environmentManagedByLabel: environment.Name,
			environmentRevisionLabel:  strconv.FormatInt(revision, 10),
		},
		Immutable: &immutable,
		Data: map[string]string{
			workspacesv1alpha1.EnvironmentEnvSpecKey: string(content.envSpec),
		},
	}

	if content.image != "" {
		configMap.Annotations = map[string]string{
			environmentRevisionImageAnnotation: content.image,
		}
	}

	if content.activation != nil {
		data, err := json.Marshal(content.activation)
		if err != nil {
			return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("encode revision activation: %w", err)
		}

		configMap.Data[workspacesv1alpha1.EnvironmentActivationKey] = string(data)
	}

	err := controllerutil.SetControllerReference(environment, configMap, r.Scheme)
	if err != nil {
		return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("set WorkspaceEnvironment owner on revision ConfigMap: %w", err)
	}

	err = r.Create(ctx, configMap)
	if apierrors.IsAlreadyExists(err) { //nolint:nestif // legacy multi-step branch
		existing := new(corev1.ConfigMap)

		err := r.Get(ctx, client.ObjectKeyFromObject(configMap), existing)
		if err != nil {
			return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("get revision ConfigMap: %w", err)
		}

		if !metav1.IsControlledBy(existing, environment) {
			return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("revision ConfigMap %s is not owned by WorkspaceEnvironment %s", existing.Name, environment.Name)
		}

		if !maps.Equal(existing.Data, configMap.Data) ||
			existing.Annotations[environmentRevisionImageAnnotation] != configMap.Annotations[environmentRevisionImageAnnotation] {
			// An earlier interrupted promotion left a stale immutable ConfigMap
			// for this unrecorded revision number; replace it with the new content.
			err := r.Delete(ctx, existing)
			if err != nil && !apierrors.IsNotFound(err) {
				return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("delete stale revision ConfigMap: %w", err)
			}

			err = r.Create(ctx, configMap)
			if err != nil {
				return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("recreate revision ConfigMap: %w", err)
			}
		}
	} else if err != nil {
		return workspacesv1alpha1.EnvironmentRevision{}, fmt.Errorf("create revision ConfigMap: %w", err)
	}

	entry.EnvSpecRef = &workspacesv1alpha1.LocalReference{Name: configMap.Name}
	entry.EnvSpecDigest = content.digest()
	entry.Activation = composeEnvironmentActivation(content.activation, content.spec, environment.Spec)

	return entry, nil
}

// reconcileEnvironmentActivation records the next revision, with the volume,
// image, and EnvSpec of the current one, when spec.pathPrepend or
// spec.shellHooks no longer compose into the current revision's activation.
// Workspaces created later activate the new values without a replay, and
// Workspaces pinned to the current revision keep theirs. Status changes are
// mutated on environment for Scope.Flush to persist.
func (r *WorkspaceEnvironmentReconciler) reconcileEnvironmentActivation(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment) error {
	current := findEnvironmentRevision(environment.Status, environment.Status.CurrentRevision)
	if current == nil || current.VolumeClaimName == "" {
		return nil
	}

	content, err := r.fetchEnvironmentRevisionContent(ctx, environment.Namespace, current)
	if err != nil {
		return err
	}

	if equality.Semantic.DeepEqual(composeEnvironmentActivation(content.activation, content.spec, environment.Spec), current.Activation) {
		return nil
	}

	revision := environment.Status.CurrentRevision + 1

	entry, err := r.createEnvironmentRevision(ctx, environment, revision, current.VolumeClaimName, content)
	if err != nil {
		return err
	}

	entry.Image = current.Image
	environment.Status.CurrentRevision = revision
	recordEnvironmentRevision(&environment.Status, entry)

	environment.Status.Activation = entry.Activation.DeepCopy()

	logf.FromContext(ctx).Info("Recorded WorkspaceEnvironment activation revision", "revision", revision, "volumeClaim", entry.VolumeClaimName)

	return nil
}

// fetchEnvironmentRevisionContent reads the content that entry stores, or
// returns an empty content when the revision has no EnvSpec.
func (r *WorkspaceEnvironmentReconciler) fetchEnvironmentRevisionContent(ctx context.Context, namespace string, entry *workspacesv1alpha1.EnvironmentRevision) (environmentRevisionContent, error) {
	if entry == nil || entry.EnvSpecRef == nil {
		return environmentRevisionContent{}, nil
	}

	configMap := new(corev1.ConfigMap)

	err := r.Get(ctx, types.NamespacedName{Name: entry.EnvSpecRef.Name, Namespace: namespace}, configMap)
	if err != nil {
		return environmentRevisionContent{}, fmt.Errorf("get revision %d ConfigMap: %w", entry.Revision, err)
	}

	return decodeEnvironmentRevisionContent(configMap)
}

// collectEnvironmentRevisions deletes the revisions beyond the newest
// environmentRevisionsKept that no Workspace pins, with the ConfigMaps and
// volume claims that only they use. It never collects the current revision.
func (r *WorkspaceEnvironmentReconciler) collectEnvironmentRevisions(ctx context.Context, key types.NamespacedName) error {
	environment := new(workspacesv1alpha1.WorkspaceEnvironment)

	err := r.Get(ctx, key, environment)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	changed, err := r.collectEnvironmentRevisionsForObject(ctx, environment)
	if err != nil || !changed {
		return err
	}

	err = r.Status().Update(ctx, environment)
	if err != nil {
		return fmt.Errorf("remove collected WorkspaceEnvironment revisions: %w", err)
	}

	return nil
}

func (r *WorkspaceEnvironmentReconciler) collectEnvironmentRevisionsForObject(
	ctx context.Context,
	environment *workspacesv1alpha1.WorkspaceEnvironment,
) (bool, error) {
	revisions := slices.SortedFunc(slices.Values(environment.Status.Revisions), func(left, right workspacesv1alpha1.EnvironmentRevision) int {
		return cmp.Compare(right.Revision, left.Revision)
	})
	// The blank revision holds nothing a later revision lacks, so it is
	// collected as soon as it is not current, unless a Workspace pins it.
	candidates := lo.Filter(revisions, func(entry workspacesv1alpha1.EnvironmentRevision, index int) bool {
		return (index >= environmentRevisionsKept || isBlankEnvironmentRevision(entry)) && entry.Revision != environment.Status.CurrentRevision
	})
	if len(candidates) == 0 {
		return false, nil
	}

	workspaces := new(workspacesv1alpha1.WorkspaceList)

	err := r.List(ctx, workspaces, client.InNamespace(environment.Namespace), client.MatchingFields{environmentReferenceIndex: environment.Name})
	if err != nil {
		return false, fmt.Errorf("list Workspaces of WorkspaceEnvironment: %w", err)
	}

	pinned := make(map[int64]bool)

	for _, workspace := range workspaces.Items {
		for _, pin := range workspace.Status.Environments {
			if pin.Name == environment.Name {
				pinned[pin.Revision] = true
			}
		}
	}

	collected := lo.Filter(candidates, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) bool { return !pinned[entry.Revision] })
	if len(collected) == 0 {
		return false, nil
	}

	kept := lo.Reject(revisions, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) bool {
		return lo.ContainsBy(collected, func(collected workspacesv1alpha1.EnvironmentRevision) bool {
			return collected.Revision == entry.Revision
		})
	})
	keptClaims := lo.Map(kept, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) string { return entry.VolumeClaimName })
	keptClaims = append(keptClaims, environment.Status.CurrentVolumeClaimName, environment.Status.DraftVolumeClaimName)

	for _, entry := range collected {
		if entry.EnvSpecRef != nil {
			configMap := &corev1.ConfigMap{
				Name:      entry.EnvSpecRef.Name,
				Namespace: environment.Namespace,
			}

			err := r.deleteOwned(ctx, environment, configMap)
			if err != nil {
				return false, fmt.Errorf("delete revision %d ConfigMap: %w", entry.Revision, err)
			}
		}

		if entry.VolumeClaimName != "" && !lo.Contains(keptClaims, entry.VolumeClaimName) {
			claim := new(corev1.PersistentVolumeClaim)

			err := r.Get(ctx, types.NamespacedName{
				Name:      entry.VolumeClaimName,
				Namespace: environment.Namespace,
			}, claim)
			if err != nil {
				if !apierrors.IsNotFound(err) {
					return false, fmt.Errorf("get revision %d PersistentVolumeClaim: %w", entry.Revision, err)
				}
			} else if volumeclaim.CheckOwner(claim, environment) == nil {
				err := r.Delete(ctx, claim)
				if client.IgnoreNotFound(err) != nil {
					return false, fmt.Errorf("delete revision %d PersistentVolumeClaim: %w", entry.Revision, err)
				}
			}
		}
	}

	environment.Status.Revisions = kept

	logf.FromContext(ctx).Info("Collected WorkspaceEnvironment revisions", "revisions", lo.Map(collected, func(entry workspacesv1alpha1.EnvironmentRevision, _ int) int64 { return entry.Revision }))

	return true, nil
}

// deleteOwned deletes object when environment controls it. A missing object
// is already deleted, and one that another owner controls is left alone.
func (r *WorkspaceEnvironmentReconciler) deleteOwned(ctx context.Context, environment *workspacesv1alpha1.WorkspaceEnvironment, object client.Object) error {
	err := r.Get(ctx, client.ObjectKeyFromObject(object), object)
	if err != nil {
		return client.IgnoreNotFound(err)
	}

	if !metav1.IsControlledBy(object, environment) {
		return nil
	}

	return client.IgnoreNotFound(r.Delete(ctx, object))
}

// environmentReferenceNames indexes a Workspace by the WorkspaceEnvironments
// it lists or pins.
func environmentReferenceNames(object client.Object) []string {
	workspace, ok := object.(*workspacesv1alpha1.Workspace)
	if !ok {
		return nil
	}

	names := lo.Map(workspace.Spec.Environments, func(entry workspacesv1alpha1.WorkspaceEnvironmentReference, _ int) string { return entry.Name })
	names = append(names, lo.Map(workspace.Status.Environments, func(pin workspacesv1alpha1.PinnedEnvironment, _ int) string { return pin.Name })...)

	return lo.Uniq(names)
}
