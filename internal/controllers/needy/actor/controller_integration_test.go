//go:build integration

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

package actorctrl

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
)

func TestActorManagerWatches(t *testing.T) { //nolint:paralleltest // one envtest API server for the test
	scheme := needyTestScheme(t)
	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}
	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() {
		assert.NoError(t, env.Stop())
	})

	kube, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		Controller:             config.Controller{SkipNameValidation: ptr.To(true)},
	})
	require.NoError(t, err)
	require.NoError(t, NewReconciler(mgr.GetClient(), scheme, needyTestConfig(), WithDialer(newFakeDaemon())).SetupWithManager(mgr))

	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)

	go func() {
		assert.NoError(t, mgr.Start(ctx))
	}()

	// ROOT CAUSE:
	//
	// DaemonReady needs both the daemon Deployment and the manager's client
	// Secret, and it waits for them without a requeue. The controller
	// watched only the Deployment. When the Secret reached the cache after
	// the Deployment was already available, nothing woke the Actor.
	//
	// The controller now also watches the daemon client Secret.
	t.Run("a daemon client Secret that appears late wakes the Actor", func(t *testing.T) {
		require.NoError(t, kube.Create(ctx, &corev1.Namespace{Name: testNamespace}))

		deployment := &appsv1.Deployment{
			Name:      needyobj.DaemonName,
			Namespace: testNamespace,
			Spec:      needyobj.DaemonDeploymentSpec(needyTestConfig(), 1),
		}
		require.NoError(t, kube.Create(ctx, deployment))
		deployment.Status = appsv1.DeploymentStatus{
			Replicas:          1,
			UpdatedReplicas:   1,
			ReadyReplicas:     1,
			AvailableReplicas: 1,
		}
		require.NoError(t, kube.Status().Update(ctx, deployment))

		require.NoError(t, kube.Create(ctx, testActor()))

		daemonReady := func() *metav1.Condition {
			actor := new(workspacesv1alpha1.Actor)
			if kube.Get(ctx, client.ObjectKey{Namespace: testNamespace, Name: testActorName}, actor) != nil {
				return nil
			}

			return meta.FindStatusCondition(actor.Status.Conditions, workspacesv1alpha1.ActorConditionDaemonReady)
		}
		require.Eventually(t, func() bool {
			cond := daemonReady()
			return cond != nil && cond.Reason == workspacesv1alpha1.ActorReasonWaitingForDaemon
		}, 30*time.Second, 100*time.Millisecond, "the Actor waits for the daemon client Secret")

		require.NoError(t, kube.Create(ctx, &corev1.Secret{
			Name:      needyobj.ClientSecretName,
			Namespace: testNamespace,
			Labels:    map[string]string{metadata.LabelSecretConsumer: "needy"},
			Data:      map[string][]byte{needyobj.ClientTokenKey: []byte("needy-client.rc.token")},
		}))

		assert.Eventually(t, func() bool {
			cond := daemonReady()
			return cond != nil && cond.Status == metav1.ConditionTrue
		}, 15*time.Second, 100*time.Millisecond, "the client Secret wakes the Actor")
	})
}
