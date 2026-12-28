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

package gateway_test

import (
	"context"
	"testing"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	"github.com/nekomeowww/rc/pkg/pki/zerotrust/providerspiffe"
)

const (
	testNamespace     = "team-a"
	testWorkspaceName = "dev-1"
	// testWorkspaceKey is the "<namespace>/<name>" key of the test Workspace in a resolver.
	testWorkspaceKey = testNamespace + "/" + testWorkspaceName
)

func TestKubernetesResolverDetectsSPIFFEVolume(t *testing.T) {
	t.Parallel()

	scheme := runtime.NewScheme()
	require.NoError(t, corev1.AddToScheme(scheme))
	require.NoError(t, workspacesv1alpha1.AddToScheme(scheme))

	ws := &workspacesv1alpha1.Workspace{
		Name: testWorkspaceName, Namespace: testNamespace,
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			DataPlane:    &workspacesv1alpha1.WorkspaceDataPlaneSpec{Enabled: true},
		},
		Status: workspacesv1alpha1.WorkspaceStatus{PodName: testWorkspaceName},
	}
	readOnly := true
	pod := &corev1.Pod{
		Name: testWorkspaceName, Namespace: testNamespace,
		Spec: corev1.PodSpec{
			Volumes: []corev1.Volume{{
				Name: "spiffe-workload-api",
				CSI:  &corev1.CSIVolumeSource{Driver: providerspiffe.CSIDriverName, ReadOnly: &readOnly},
			}},
		},
		Status: corev1.PodStatus{
			PodIP: "192.0.2.5",
			Conditions: []corev1.PodCondition{{
				Type:   corev1.PodReady,
				Status: corev1.ConditionTrue,
			}},
		},
	}

	kubeClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ws, pod).Build()
	td := spiffeid.RequireTrustDomainFromString("cluster.example.com")
	resolver := &gateway.KubernetesResolver{
		Client:      kubeClient,
		TrustDomain: td,
	}

	target, err := resolver.Resolve(context.Background(), testNamespace, testWorkspaceName)
	require.NoError(t, err)
	require.True(t, target.Ready)
	require.Equal(t, "spiffe://cluster.example.com/ns/team-a/ws/dev-1", target.SPIFFEID.String())
}
