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

package environmentctrl

import (
	stderrors "errors"

	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/k8s/podspec"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmenteditor"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// environmentPass is the state the phases of one environmentPass share: the reconciled
// Environment and what several phases observe, read from the cache once.
type environmentPass struct {
	*reconcilex.Pass[*workspacesv1alpha1.WorkspaceEnvironment]

	cfg managerconfig.ResolvedEnvironmentConfig
	// podLogs is the reconciler's PodLogs as the pass started, or nil.
	// NOTICE: it is read per pass, not held by BuiltPhase, because PodLogs
	// is an exported field that callers, the integration tests among them,
	// replace after the first Reconcile built the phase table.
	podLogs PodLogReader
	// platform is the resolved runtime platform; it is the zero value when
	// platformErr says why the OS and placement do not resolve.
	platform    podspec.Runtime
	platformErr error
	// execs are the WorkspaceExecs that target this Environment.
	execs []workspacesv1alpha1.WorkspaceExec
	// editor is the editor Pod, or nil.
	editor *corev1.Pod
	// buildPod is the build or capture Pod, or nil.
	buildPod *corev1.Pod
	// persistedRevision is status.currentRevision as the pass read it, before
	// any phase promoted a revision in memory.
	persistedRevision int64
}

func (r *WorkspaceEnvironmentReconciler) newPass(base *reconcilex.Pass[*workspacesv1alpha1.WorkspaceEnvironment]) (*environmentPass, error) {
	snap := r.Config.Current()
	if snap == nil {
		return nil, stderrors.New("manager config store is not configured")
	}

	env := base.Object()
	pass := &environmentPass{
		Pass:              base,
		cfg:               snap.Resolved().ForEnvironment(env),
		podLogs:           r.PodLogs,
		persistedRevision: env.Status.CurrentRevision,
	}
	pass.platform, pass.platformErr = podspec.Resolve(podspec.Target{
		OS: env.Spec.OS,
		Placement: podspec.Placement{
			NodeSelector: env.Spec.NodeSelector,
			Tolerations:  env.Spec.Tolerations,
		},
	})

	execs, err := base.List[workspacesv1alpha1.WorkspaceExecList](client.InNamespace(env.Namespace), client.MatchingFields{workspaceexecs.TargetIndex: env.Name})
	if err != nil {
		return nil, err
	}

	pass.execs = lo.Filter(execs.Items, func(process workspacesv1alpha1.WorkspaceExec, _ int) bool {
		return process.Spec.TargetRef.Kind == workspacesv1alpha1.WorkspaceExecTargetWorkspaceEnvironment && process.Spec.TargetRef.Name == env.Name
	})

	pass.editor, err = base.Get[corev1.Pod](pass.key(environmenteditor.Name(env)))
	if err != nil {
		return nil, err
	}

	pass.buildPod, err = base.Get[corev1.Pod](pass.key(workspaceobj.EnvironmentBuildName(env.Name)))
	if err != nil {
		return nil, err
	}

	return pass, nil
}

func (pass *environmentPass) key(name string) types.NamespacedName {
	return types.NamespacedName{Namespace: pass.Object().Namespace, Name: name}
}

// commitPending reports whether spec.commit asks for a commit that status
// has not acknowledged. While it does, the commit owns the draft, the
// editor, and the build Pod, and the next revision number.
func (pass *environmentPass) commitPending() bool {
	env := pass.Object()
	return env.Spec.Commit > env.Status.CommittedRequest
}

// activeExecs reports whether a WorkspaceExec targeting the Environment is
// not finished.
func (pass *environmentPass) activeExecs() bool {
	return workspaceexecs.HasActive(pass.execs)
}

// ownedEditor returns the editor Pod when this Environment controls it.
func (pass *environmentPass) ownedEditor() *corev1.Pod {
	if pass.editor == nil || !metav1.IsControlledBy(pass.editor, pass.Object()) {
		return nil
	}

	return pass.editor
}

// keep reports the condition condType as status has it, for a phase that
// does not act in this pass, or fallback when status has none.
func (pass *environmentPass) keep(condType string, fallback reconcilex.Observation) reconcilex.Observation {
	cond := meta.FindStatusCondition(pass.Object().Status.Conditions, condType)
	if cond == nil {
		return fallback
	}

	switch cond.Status {
	case metav1.ConditionTrue:
		return reconcilex.Healthy(cond.Reason, "%s", cond.Message)
	case metav1.ConditionFalse:
		return reconcilex.Unhealthy(cond.Reason, "%s", cond.Message)
	default:
		return reconcilex.Unknown(cond.Reason, "%s", cond.Message)
	}
}
