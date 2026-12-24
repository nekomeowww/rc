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

package daemonctrl

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	"github.com/nekomeowww/rc/internal/needypod"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
)

func countingNeedyHarness(t *testing.T, config needypod.Config, objects ...client.Object) (*needyHarness, *k8stest.CallCounter) {
	t.Helper()

	scheme := needyTestScheme(t)
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
	counter := k8stest.NewCallCounter()
	harness := &needyHarness{
		t:      t,
		client: kube,
		now:    time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC),
	}
	harness.reconciler = NewReconciler(
		counter.Wrap(kube),
		scheme,
		config,
		WithClock(func() time.Time { return harness.now }),
	)

	return harness, counter
}

func TestNeedyCallBudget(t *testing.T) {
	t.Parallel()

	t.Run("writes nothing once the namespace holds what it needs", func(t *testing.T) {
		t.Parallel()

		config := needyTestConfig()
		config.DaemonStorageClass = "fast"
		config.NetworkPolicies = true
		harness, counter := countingNeedyHarness(t, config, executorWorkspace())
		harness.reconcile()

		counter.Reset()

		result := harness.reconcile()
		counts := counter.Snapshot()
		assert.Zero(t, counts.ObjectWrites(), "a steady-state pass creates or patches nothing")
		assert.Zero(t, counts.StatusWrites())
		assert.Zero(t, result.RequeueAfter, "watch events start the next pass")
	})

	// ROOT CAUSE:
	//
	// Kube.Ensure ran controllerutil.CreateOrPatch, which replaced the
	// Deployment's Pod template with one that lacks the fields the API server
	// defaults. The merge patch then cleared those fields, so every pass
	// patched the Deployment and the API server defaulted them again.
	//
	// The pass now compares with equality.Semantic.DeepDerivative, which
	// ignores fields rc leaves unset, and patches only when a field rc sets
	// differs.
	t.Run("does not patch fields the API server defaulted", func(t *testing.T) {
		t.Parallel()

		harness, counter := countingNeedyHarness(t, needyTestConfig(), executorWorkspace())
		harness.reconcile()

		var deployment appsv1.Deployment
		require.NoError(t, harness.get(needypod.DaemonName, &deployment))
		deployment.Spec.RevisionHistoryLimit = ptr.To[int32](10)
		deployment.Spec.ProgressDeadlineSeconds = ptr.To[int32](600)
		deployment.Spec.Template.Spec.RestartPolicy = corev1.RestartPolicyAlways
		deployment.Spec.Template.Spec.DNSPolicy = corev1.DNSClusterFirst

		for i := range deployment.Spec.Template.Spec.Containers {
			deployment.Spec.Template.Spec.Containers[i].TerminationMessagePath = corev1.TerminationMessagePathDefault
			deployment.Spec.Template.Spec.Containers[i].TerminationMessagePolicy = corev1.TerminationMessageReadFile
		}

		require.NoError(t, harness.client.Update(context.Background(), &deployment))

		counter.Reset()
		harness.reconcile()
		assert.Zero(t, counter.Snapshot().ObjectWrites())
	})

	t.Run("patches the Deployment when its replicas differ", func(t *testing.T) {
		t.Parallel()

		harness, counter := countingNeedyHarness(t, needyTestConfig(), executorWorkspace())
		harness.reconcile()

		var deployment appsv1.Deployment
		require.NoError(t, harness.get(needypod.DaemonName, &deployment))
		deployment.Spec.Replicas = ptr.To[int32](0)
		require.NoError(t, harness.client.Update(context.Background(), &deployment))

		counter.Reset()
		harness.reconcile()
		assert.Equal(t, int64(1), counter.Snapshot().ObjectWrites())

		require.NoError(t, harness.get(needypod.DaemonName, &deployment))
		assert.Equal(t, int32(1), *deployment.Spec.Replicas)
	})
}

func TestNeedySecretsCarryTheConsumerLabel(t *testing.T) {
	t.Parallel()

	harness := newNeedyHarness(t, needyTestConfig(), executorWorkspace())
	harness.reconcile()

	for _, name := range []string{
		needypod.ExecutorSecretName(testExecutorName),
		needypod.ClientSecretName,
		needypod.FilesSecretName,
	} {
		var secret corev1.Secret
		require.NoError(t, harness.get(name, &secret))
		assert.Equal(t, secretConsumerNeedy, secret.Labels[metadata.LabelSecretConsumer], name)
	}
}

func TestNeedyRequest(t *testing.T) {
	t.Parallel()

	requests := namespaceRequest(context.Background(), testActor())
	assert.Equal(t, []reconcile.Request{
		{
			Namespace: testNamespace,
			Name:      needypod.DaemonName,
		},
	}, requests)
}
