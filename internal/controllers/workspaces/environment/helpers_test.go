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
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/enva/pkg/builder"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/environmentbuild"
	rcplatform "github.com/nekomeowww/rc/internal/runtime/platform"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

// regressionFixture is a WorkspaceEnvironment and the children a test
// starts from, on a fake API server.
type regressionFixture struct {
	t      *testing.T
	scheme *runtime.Scheme
	env    *workspacesv1alpha1.WorkspaceEnvironment
	// server is the fake API server. Tests read the outcome from it.
	server client.WithWatch
}

const regressionEnvSpecConfigMap = "regression-envspec"

// newRegressionEnvironment returns a WorkspaceEnvironment named name whose
// current revision is the bound, blank revision 1.
func newRegressionEnvironment(name string) *workspacesv1alpha1.WorkspaceEnvironment {
	current := volumeclaim.Name(volumeclaim.EnvironmentCurrent, name, 1)

	return &workspacesv1alpha1.WorkspaceEnvironment{
		Name:       name,
		Namespace:  testNamespace,
		UID:        types.UID(name + "-uid"),
		Generation: 1,
		Spec: workspacesv1alpha1.WorkspaceEnvironmentSpec{
			Image: testRuntimeImage,
			Storage: workspacesv1alpha1.PersistentStorageSpec{
				StorageClassName: testStorageClass,
				Size:             resource.MustParse("10Gi"),
			},
		},
		Status: workspacesv1alpha1.WorkspaceEnvironmentStatus{
			ObservedGeneration:     1,
			CurrentRevision:        1,
			CurrentImage:           testRuntimeImage,
			CurrentVolumeClaimName: current,
			Revisions: []workspacesv1alpha1.EnvironmentRevision{
				{
					Revision:        1,
					VolumeClaimName: current,
				},
			},
		},
	}
}

func withRegressionEnvSpec(env *workspacesv1alpha1.WorkspaceEnvironment) {
	env.Spec.EnvSpec = &workspacesv1alpha1.EnvironmentEnvSpecSource{
		ConfigMapRef: corev1.ConfigMapKeySelector{
			Name: regressionEnvSpecConfigMap,
			Key:  workspacesv1alpha1.EnvironmentEnvSpecKey,
		},
	}
}

func newRegressionFixture(t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment, objs ...client.Object) *regressionFixture {
	t.Helper()

	scheme := workspacetest.NewScheme(t)

	all := append([]client.Object{env}, objs...)
	server := fake.NewClientBuilder().
		WithScheme(scheme).
		WithIndex(&workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames).
		WithIndex(&workspacesv1alpha1.Workspace{}, ReferenceIndexField, extractWorkspaceRefs).
		WithStatusSubresource(env, &corev1.PersistentVolumeClaim{}, &corev1.Pod{}, &workspacesv1alpha1.Workspace{}).
		WithObjects(all...).
		Build()

	return &regressionFixture{
		t:      t,
		scheme: scheme,
		env:    env,
		server: server,
	}
}

// owned sets env as the controller of obj and returns obj.
func owned[T client.Object](t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment, obj T) T {
	t.Helper()
	require.NoError(t, controllerutil.SetControllerReference(env, obj, workspacetest.NewScheme(t)))

	return obj
}

// boundClaim returns a bound PVC named name of env's storage shape.
func boundClaim(t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment, name string) *corev1.PersistentVolumeClaim {
	t.Helper()

	claim := owned(t, env, environmentVolumeClaim(env, name, ""))
	claim.Status.Phase = corev1.ClaimBound

	return claim
}

func regressionEnvSpecSource() *corev1.ConfigMap {
	return &corev1.ConfigMap{
		Name:      regressionEnvSpecConfigMap,
		Namespace: testNamespace,
		Data: map[string]string{
			workspacesv1alpha1.EnvironmentEnvSpecKey: testValidEnvSpec,
		},
	}
}

// succeededBuildPod returns a build Pod of env that built testValidEnvSpec
// onto the PVC claimName and reported its result.
func succeededBuildPod(t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment, claimName string) *corev1.Pod {
	t.Helper()

	applied, err := json.Marshal(builder.ApplyResult{})
	require.NoError(t, err)

	return owned(t, env, &corev1.Pod{
		Name:      workspaceobj.EnvironmentBuildName(env.Name),
		Namespace: env.Namespace,
		Annotations: map[string]string{
			environmentbuild.DigestAnnotation: workspacesv1alpha1.ComputeEnvSpecDigest([]byte(testValidEnvSpec)),
			environmentbuild.ClaimAnnotation:  claimName,
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodSucceeded,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: rcplatform.BuildApplyContainerName,
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{Message: string(applied)},
					},
				},
			},
		},
	})
}

// reconciler returns a reconciler that reads the cache through cached and
// the API server through the fake server.
func (f *regressionFixture) reconciler(cached client.Client) *WorkspaceEnvironmentReconciler {
	return &WorkspaceEnvironmentReconciler{
		Client:    cached,
		APIReader: f.server,
		Scheme:    f.scheme,
		Config:    workspacetest.NewManagerConfigStore(f.t),
	}
}

func (f *regressionFixture) reconcile(r *WorkspaceEnvironmentReconciler) error {
	_, err := r.Reconcile(context.Background(), reconcile.Request{NamespacedName: client.ObjectKeyFromObject(f.env)})

	return err
}

func (f *regressionFixture) environment() *workspacesv1alpha1.WorkspaceEnvironment {
	f.t.Helper()

	env := new(workspacesv1alpha1.WorkspaceEnvironment)
	require.NoError(f.t, f.server.Get(context.Background(), client.ObjectKeyFromObject(f.env), env))

	return env
}

// exists reports whether the API server has obj's kind named name.
func (f *regressionFixture) exists(obj client.Object, name string) bool {
	f.t.Helper()

	err := f.server.Get(context.Background(), types.NamespacedName{Namespace: testNamespace, Name: name}, obj)
	if apierrors.IsNotFound(err) {
		return false
	}

	require.NoError(f.t, err)

	return true
}

// pendingCommit returns the pending commit ConfigMap of env, as rcctl writes
// it, with envSpec.
func pendingCommit(t *testing.T, env *workspacesv1alpha1.WorkspaceEnvironment, envSpec string) *corev1.ConfigMap {
	t.Helper()

	activation, err := json.Marshal(workspacesv1alpha1.EnvironmentActivation{})
	require.NoError(t, err)

	pending := &corev1.ConfigMap{
		Name:      workspacesv1alpha1.EnvironmentPendingCommitName(env.Name),
		Namespace: env.Namespace,
		Labels: map[string]string{
			workspacesv1alpha1.EnvironmentLabel: env.Name,
		},
		Data: map[string]string{
			workspacesv1alpha1.EnvironmentEnvSpecKey:    envSpec,
			workspacesv1alpha1.EnvironmentActivationKey: string(activation),
		},
	}
	// rcctl sets a non-controller owner reference.
	require.NoError(t, controllerutil.SetOwnerReference(env, pending, workspacetest.NewScheme(t)))

	return pending
}

const (
	regressionSystemSpecA = "schemaVersion: envspec/v1\nplatform:\n  os: linux\n  arch: amd64\nbase:\n  image: ubuntu:24.04\nsystem:\n  packageManager: apt\n  packages:\n    - curl\n"
	regressionSystemSpecB = "schemaVersion: envspec/v1\nplatform:\n  os: linux\n  arch: amd64\nbase:\n  image: ubuntu:24.04\nsystem:\n  packageManager: apt\n  packages:\n    - jq\n"
)

const (
	testNamespace      = "default"
	testStorageClass   = "fast-csi"
	testRuntimeImage   = "ghcr.io/example/workspace:test"
	testRCKubeImage    = "ghcr.io/example/rc-kube:test"
	testTrueValue      = "true"
	testHomeRevision   = "home-rev-1"
	testEnvKind        = "WorkspaceEnvironment"
	testStatusSub      = "status"
	testValidEnvSpec   = "schemaVersion: envspec/v1\nplatform:\n  arch: amd64\nbase:\n  image: ubuntu:24.04\n"
	testFailedStepName = "tools"
)

func extractWorkspaceRefs(obj client.Object) []string {
	ws, ok := obj.(*workspacesv1alpha1.Workspace)
	if !ok {
		return nil
	}

	return ExtractWorkspaceReferences(ws)
}

func environmentEditorPod(environment *workspacesv1alpha1.WorkspaceEnvironment, draftClaimName string) (*corev1.Pod, error) {
	return workspaceobj.NewEditorPod(environment, draftClaimName, environment.EditorImage(), testRCKubeImage)
}

func environmentVolumeClaim(environment *workspacesv1alpha1.WorkspaceEnvironment, name string, source string) *corev1.PersistentVolumeClaim {
	return environmentclaims.New(environment, environmentclaims.Inputs{
		Name:             name,
		SourceClaimName:  source,
		VolumeMode:       environment.Spec.Storage.VolumeModeOrDefault(),
		StorageClassName: environment.Spec.Storage.StorageClassName,
	})
}

type fakeHistoryPruner struct {
	calls int
}

func (p *fakeHistoryPruner) PruneHistory(_ context.Context, _ processruntime.Target, _ processruntime.HistoryPolicy) error {
	p.calls++
	return nil
}
