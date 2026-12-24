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

package runtimedefinitionctrl_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	runtimedefinitionctrl "github.com/nekomeowww/rc/internal/controllers/configs/runtimedefinition"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

const (
	waitTimeout  = 20 * time.Second
	pollInterval = 50 * time.Millisecond
	brokenWhen   = "labels["
)

var (
	testCfg    *rest.Config
	testScheme *runtime.Scheme
	testClient client.Client
)

func TestMain(m *testing.M) {
	logf.SetLogger(zap.New(zap.WriteTo(os.Stderr), zap.UseDevMode(true)))

	testScheme = runtime.NewScheme()
	must(clientgoscheme.AddToScheme(testScheme))
	must(configsv1alpha1.AddToScheme(testScheme))

	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
		BinaryAssetsDirectory: firstEnvtestBinaryDir(),
	}

	cfg, err := env.Start()
	must(err)

	testCfg = cfg
	testClient, err = client.New(cfg, client.Options{Scheme: testScheme})
	must(err)

	code := m.Run()

	must(env.Stop())
	os.Exit(code)
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}

// firstEnvtestBinaryDir finds the binaries installed by make setup-envtest so
// the suite also runs without KUBEBUILDER_ASSETS (for example from an IDE).
func firstEnvtestBinaryDir() string {
	base := filepath.Join("..", "..", "..", "..", "bin", "k8s")

	entries, err := os.ReadDir(base)
	if err != nil {
		return ""
	}

	for _, entry := range entries {
		if entry.IsDir() {
			return filepath.Join(base, entry.Name())
		}
	}

	return ""
}

// startManager runs a manager with only the RuntimeDefinition controller,
// through its real setup, with a counting client. Cancel the returned
// context's cancel func to stop it, as a manager restart does.
func startManager(t *testing.T) (*k8stest.CallCounter, context.CancelFunc) {
	t.Helper()

	counter := k8stest.NewCallCounter()
	mgr, err := ctrl.NewManager(testCfg, ctrl.Options{
		Scheme:  testScheme,
		Metrics: metricsserver.Options{BindAddress: "0"},
		NewClient: func(config *rest.Config, options client.Options) (client.Client, error) {
			c, err := client.NewWithWatch(config, options)
			if err != nil {
				return nil, err
			}

			return counter.Wrap(c), nil
		},
		// NOTICE: each subtest starts its own manager in this process, and
		// controller-runtime rejects a second controller with the same name.
		Controller: config.Controller{SkipNameValidation: ptr.To(true)},
	})
	require.NoError(t, err)
	require.NoError(t, runtimedefinitionctrl.SetupWithManager(mgr))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- mgr.Start(ctx) }()

	stop := func() {
		cancel()
		require.NoError(t, <-done)
	}
	t.Cleanup(func() {
		if ctx.Err() == nil {
			stop()
		}
	})

	return counter, stop
}

func createDefinition(t *testing.T, name, when string) *configsv1alpha1.RuntimeDefinition {
	t.Helper()

	def := &configsv1alpha1.RuntimeDefinition{
		Name: name,
		Spec: configsv1alpha1.RuntimeDefinitionSpec{
			Match: configsv1alpha1.RuntimeDefinitionMatch{When: when},
		},
	}
	require.NoError(t, testClient.Create(context.Background(), def))
	t.Cleanup(func() { _ = testClient.Delete(context.Background(), def) })

	return def
}

// waitForAccepted waits until Accepted describes the definition's current
// generation with status and returns the condition.
func waitForAccepted(t *testing.T, name string, status metav1.ConditionStatus) metav1.Condition {
	t.Helper()

	var got metav1.Condition

	require.Eventually(t, func() bool {
		var def configsv1alpha1.RuntimeDefinition
		if testClient.Get(context.Background(), client.ObjectKey{Name: name}, &def) != nil {
			return false
		}

		cond := meta.FindStatusCondition(def.Status.Conditions, configsv1alpha1.RuntimeDefinitionConditionAccepted)
		if cond == nil || cond.ObservedGeneration != def.Generation || cond.Status != status {
			return false
		}

		got = *cond

		return true
	}, waitTimeout, pollInterval, "RuntimeDefinition %s never became Accepted=%s", name, status)

	return got
}

func readyOf(t *testing.T, name string) *metav1.Condition {
	t.Helper()

	var def configsv1alpha1.RuntimeDefinition
	require.NoError(t, testClient.Get(context.Background(), client.ObjectKey{Name: name}, &def))

	return meta.FindStatusCondition(def.Status.Conditions, configsv1alpha1.RuntimeDefinitionConditionReady)
}

func TestRuntimeDefinitionController(t *testing.T) { //nolint:paralleltest // shares one envtest API server and starts managers
	t.Run("accepts a valid definition", func(t *testing.T) { //nolint:paralleltest // managers would re-validate each other's definitions
		_, _ = startManager(t)
		createDefinition(t, "valid", `hasGPU && labels["team"] == "ml"`)

		cond := waitForAccepted(t, "valid", metav1.ConditionTrue)
		assert.Equal(t, configsv1alpha1.RuntimeDefinitionReasonAccepted, cond.Reason)

		ready := readyOf(t, "valid")
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionTrue, ready.Status)
	})

	t.Run("rejects a definition whose when expression does not compile", func(t *testing.T) { //nolint:paralleltest // managers would re-validate each other's definitions
		_, _ = startManager(t)
		createDefinition(t, "broken", brokenWhen)

		cond := waitForAccepted(t, "broken", metav1.ConditionFalse)
		assert.Equal(t, configsv1alpha1.RuntimeDefinitionReasonInvalid, cond.Reason)
		assert.Contains(t, cond.Message, `spec.match.when: Invalid value: "labels["`)
		assert.Contains(t, cond.Message, "compile CEL expression")

		ready := readyOf(t, "broken")
		require.NotNil(t, ready)
		assert.Equal(t, metav1.ConditionFalse, ready.Status)
		assert.Equal(t, configsv1alpha1.RuntimeDefinitionReasonInvalid, ready.Reason)
	})

	t.Run("accepts a rejected definition once its expression is fixed", func(t *testing.T) { //nolint:paralleltest // managers would re-validate each other's definitions
		_, _ = startManager(t)
		def := createDefinition(t, "fixed", brokenWhen)
		waitForAccepted(t, "fixed", metav1.ConditionFalse)

		require.NoError(t, testClient.Get(context.Background(), client.ObjectKeyFromObject(def), def))
		def.Spec.Match.When = `labels["team"] == "ml"`
		require.NoError(t, testClient.Update(context.Background(), def))

		cond := waitForAccepted(t, "fixed", metav1.ConditionTrue)
		assert.Equal(t, def.Generation, cond.ObservedGeneration)
	})

	// A manager upgrade can change the CEL environment without any edit to a
	// definition. The new manager must re-validate every definition when it
	// starts, so a status written by an older manager is not trusted.
	t.Run("re-validates every definition when the manager starts", func(t *testing.T) { //nolint:paralleltest // managers would re-validate each other's definitions
		createDefinition(t, "restart-broken", brokenWhen)
		createDefinition(t, "restart-valid", "hasGPU")

		_, stop := startManager(t)
		waitForAccepted(t, "restart-broken", metav1.ConditionFalse)
		waitForAccepted(t, "restart-valid", metav1.ConditionTrue)
		stop()

		// Stand in for an older manager whose CEL environment judged both
		// definitions the other way.
		setAccepted(t, "restart-broken", metav1.ConditionTrue, configsv1alpha1.RuntimeDefinitionReasonAccepted, "valid under the old CEL environment")
		setAccepted(t, "restart-valid", metav1.ConditionFalse, configsv1alpha1.RuntimeDefinitionReasonInvalid, "invalid under the old CEL environment")

		_, _ = startManager(t)
		waitForAccepted(t, "restart-broken", metav1.ConditionFalse)
		waitForAccepted(t, "restart-valid", metav1.ConditionTrue)
	})

	t.Run("makes no writes in steady state", func(t *testing.T) { //nolint:paralleltest // managers would re-validate each other's definitions
		counter, _ := startManager(t)
		createDefinition(t, "steady-valid", "hasGPU")
		createDefinition(t, "steady-broken", brokenWhen)
		waitForAccepted(t, "steady-valid", metav1.ConditionTrue)
		waitForAccepted(t, "steady-broken", metav1.ConditionFalse)

		// NOTICE: the controller's own status write produces one more watch
		// event per definition. Give those passes time to run before the
		// budget window starts.
		time.Sleep(time.Second)
		counter.Reset()

		// Touching metadata wakes the controller without a spec change.
		for _, name := range []string{"steady-valid", "steady-broken"} {
			annotate(t, name)
		}

		time.Sleep(2 * time.Second)

		counts := counter.Snapshot()
		assert.Zero(t, counts.ObjectWrites(), "object writes: %+v", counts)
		assert.Zero(t, counts.StatusWrites(), "status writes: %+v", counts)
	})
}

// TestReconcilerSteadyState calls the Reconciler directly, so the result of
// each pass is visible: a pass over an up-to-date definition makes no writes
// and asks for no requeue.
func TestReconcilerSteadyState(t *testing.T) { //nolint:paralleltest // shares one envtest API server
	for _, tc := range []struct { //nolint:paralleltest // shares one envtest API server
		name string
		when string
	}{
		{name: "direct-valid", when: "hasGPU"},
		{name: "direct-broken", when: brokenWhen},
	} {
		t.Run("makes no writes and no requeue for "+tc.name, func(t *testing.T) {
			counter := k8stest.NewCallCounter()
			base, err := client.NewWithWatch(testCfg, client.Options{Scheme: testScheme})
			require.NoError(t, err)

			r, err := runtimedefinitionctrl.New(reconcilex.NewKube(counter.Wrap(base), reconcilex.WithScheme(testScheme)))
			require.NoError(t, err)

			createDefinition(t, tc.name, tc.when)
			req := ctrl.Request{Name: tc.name}

			res, err := r.Reconcile(context.Background(), req)
			require.NoError(t, err)
			assert.Zero(t, res)
			assert.EqualValues(t, 1, counter.Snapshot().StatusWrites(), "the first pass writes Accepted")

			counter.Reset()

			res, err = r.Reconcile(context.Background(), req)
			require.NoError(t, err)
			assert.Zero(t, res)

			counts := counter.Snapshot()
			assert.Zero(t, counts.ObjectWrites(), "object writes: %+v", counts)
			assert.Zero(t, counts.StatusWrites(), "status writes: %+v", counts)
			assert.EqualValues(t, 1, counts.Reads(), "a pass reads only the definition: %+v", counts)
		})
	}
}

func setAccepted(t *testing.T, name string, status metav1.ConditionStatus, reason, message string) {
	t.Helper()

	var def configsv1alpha1.RuntimeDefinition
	require.NoError(t, testClient.Get(context.Background(), client.ObjectKey{Name: name}, &def))

	meta.SetStatusCondition(&def.Status.Conditions, metav1.Condition{
		Type:               configsv1alpha1.RuntimeDefinitionConditionAccepted,
		Status:             status,
		Reason:             reason,
		Message:            message,
		ObservedGeneration: def.Generation,
	})
	require.NoError(t, testClient.Status().Update(context.Background(), &def))
}

func annotate(t *testing.T, name string) {
	t.Helper()

	var def configsv1alpha1.RuntimeDefinition
	require.NoError(t, testClient.Get(context.Background(), client.ObjectKey{Name: name}, &def))

	patch := client.MergeFrom(def.DeepCopy())
	def.Annotations = map[string]string{"example.com/touched": time.Now().Format(time.RFC3339Nano)}
	require.NoError(t, testClient.Patch(context.Background(), &def, patch))
}
