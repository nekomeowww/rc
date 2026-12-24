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

package workspaces_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	logf "sigs.k8s.io/controller-runtime/pkg/log"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/models/environmentclaims"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
	"github.com/nekomeowww/rc/internal/objects/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	// +kubebuilder:scaffold:imports
)

const (
	testRunnerImage            = workspacetest.DefaultRunnerImage
	testRCKubeImage            = "ghcr.io/example/rc/rc-kube:test"
	testRuntimeImage           = "workspace:test"
	testTrueValue              = "true"
	testHomeEnvironment        = "ubuntu-dev"
	testEnvironmentReadyReason = "EnvironmentReady"
	testShellHookName          = "aliases"
)

// These tests use Ginkgo (BDD-style Go testing framework). Refer to
// http://onsi.github.io/ginkgo/ to learn more about Ginkgo.

var (
	ctx       context.Context
	cancel    context.CancelFunc
	testEnv   *envtest.Environment
	cfg       *rest.Config
	k8sClient client.Client
)

func TestControllers(t *testing.T) { //nolint:paralleltest // serial test (env/cwd/global state)
	RegisterFailHandler(Fail)

	RunSpecs(t, "Controller Suite")
}

var _ = BeforeSuite(func() {
	logf.SetLogger(zap.New(zap.WriteTo(GinkgoWriter), zap.UseDevMode(true)))

	ctx, cancel = context.WithCancel(context.TODO()) //nolint:fatcontext // BeforeSuite initializes package-level suite context

	var err error

	err = workspacesv1alpha1.AddToScheme(scheme.Scheme)
	Expect(err).NotTo(HaveOccurred())

	err = repositoriesv1alpha1.AddToScheme(scheme.Scheme)
	Expect(err).NotTo(HaveOccurred())

	// +kubebuilder:scaffold:scheme

	By("bootstrapping test environment")

	testEnv = &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}

	// Retrieve the first found binary directory to allow running tests from IDEs
	if getFirstFoundEnvTestBinaryDir() != "" {
		testEnv.BinaryAssetsDirectory = getFirstFoundEnvTestBinaryDir()
	}

	// cfg is defined in this file globally.
	cfg, err = testEnv.Start()
	Expect(err).NotTo(HaveOccurred())
	Expect(cfg).NotTo(BeNil())

	direct, err := client.New(cfg, client.Options{Scheme: scheme.Scheme})
	Expect(err).NotTo(HaveOccurred())
	Expect(direct).NotTo(BeNil())

	k8sClient = withCacheIndexes(direct)
})

// cacheIndexedClient answers List calls that select by a manager cache field
// index, which the API server does not know, by listing without the selector
// and filtering with the index function. Other calls go to the API server.
type cacheIndexedClient struct {
	client.Client

	indexes map[string]client.IndexerFunc
}

// withCacheIndexes registers the manager cache indexes the Workspace phase
// table lists by on a direct client.
func withCacheIndexes(direct client.Client) client.Client {
	return cacheIndexedClient{
		Client: direct,
		indexes: map[string]client.IndexerFunc{
			workspace.WorktreeHolderIndex:   workspace.WorktreeHolderIndexValues,
			workspace.RepositoryHolderIndex: workspace.RepositoryHolderIndexValues,
		},
	}
}

func (c cacheIndexedClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	listOpts := new(client.ListOptions).ApplyOptions(opts)
	if listOpts.FieldSelector == nil {
		return c.Client.List(ctx, list, opts...)
	}

	requirements := listOpts.FieldSelector.Requirements()
	if len(requirements) != 1 {
		return c.Client.List(ctx, list, opts...)
	}

	extract, ok := c.indexes[requirements[0].Field]
	if !ok {
		return c.Client.List(ctx, list, opts...)
	}

	want := requirements[0].Value
	listOpts.FieldSelector = nil

	err := c.Client.List(ctx, list, listOpts)
	if err != nil {
		return err
	}

	items, err := meta.ExtractList(list)
	if err != nil {
		return err
	}

	matched := make([]runtime.Object, 0, len(items))
	for _, item := range items {
		object, ok := item.(client.Object)
		if ok && slices.Contains(extract(object), want) {
			matched = append(matched, item)
		}
	}

	return meta.SetList(list, matched)
}

var _ = AfterSuite(func() {
	By("tearing down the test environment")
	cancel()
	Eventually(func() error {
		return testEnv.Stop()
	}, time.Minute, time.Second).Should(Succeed())
})

// getFirstFoundEnvTestBinaryDir locates the first binary in the specified path.
// ENVTEST-based tests depend on specific binaries, usually located in paths set by
// controller-runtime. When running tests directly (e.g., via an IDE) without using
// Makefile targets, the 'BinaryAssetsDirectory' must be explicitly configured.
//
// This function streamlines the process by finding the required binaries, similar to
// setting the 'KUBEBUILDER_ASSETS' environment variable. To ensure the binaries are
// properly set up, run 'make setup-envtest' beforehand.
func getFirstFoundEnvTestBinaryDir() string {
	basePath := filepath.Join("..", "..", "..", "bin", "k8s")

	entries, err := os.ReadDir(basePath)
	if err != nil {
		logf.Log.Error(err, "Failed to read directory", "path", basePath)
		return ""
	}

	for _, entry := range entries {
		if entry.IsDir() {
			return filepath.Join(basePath, entry.Name())
		}
	}

	return ""
}

func mustTestManagerConfigStore(mutate ...func(*managerconfig.ManagerConfig)) *managerconfig.Store {
	return workspacetest.MustManagerConfigStore(mutate...)
}

func environmentVolumeClaim(
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	name string,
	source string,
) *corev1.PersistentVolumeClaim {
	return environmentclaims.New(environment, environmentclaims.Inputs{
		Name:             name,
		SourceClaimName:  source,
		VolumeMode:       environment.Spec.Storage.VolumeModeOrDefault(),
		StorageClassName: environment.Spec.Storage.StorageClassName,
	})
}

func environmentEditorPod(
	environment *workspacesv1alpha1.WorkspaceEnvironment,
	draftClaimName string,
) (*corev1.Pod, error) {
	return workspaceobj.NewEditorPod(environment, draftClaimName, environment.EditorImage(), testRCKubeImage)
}

type recordingProcessRuntime struct {
	startedTarget  processruntime.Target
	startedRequest processruntime.StartRequest
	stoppedTarget  processruntime.Target
	stoppedID      string
	startState     processruntime.State
	inspectState   processruntime.State
	stopState      processruntime.State
}

func (r *recordingProcessRuntime) Start(
	_ context.Context,
	target processruntime.Target,
	request processruntime.StartRequest,
) (processruntime.State, error) {
	r.startedTarget = target
	r.startedRequest = request

	return r.startState, nil
}

func (r *recordingProcessRuntime) Inspect(context.Context, processruntime.Target, string) (processruntime.State, error) {
	return r.inspectState, nil
}

func (r *recordingProcessRuntime) Stop(
	_ context.Context,
	target processruntime.Target,
	id string,
) (processruntime.State, error) {
	r.stoppedTarget = target
	r.stoppedID = id

	return r.stopState, nil
}

// startWorkspaceRuntime reconciles the Workspace until its runtime is Ready,
// binding its PVCs and readying its Pod the way a CSI driver and a kubelet
// would. envtest runs neither.
func startWorkspaceRuntime(reconciler reconcile.Reconciler, key types.NamespacedName) {
	GinkgoHelper()

	var ready *metav1.Condition

	for range 8 {
		_, err := reconciler.Reconcile(ctx, reconcile.Request{NamespacedName: key})
		Expect(err).NotTo(HaveOccurred())

		claims := new(corev1.PersistentVolumeClaimList)
		Expect(k8sClient.List(ctx, claims, client.InNamespace(key.Namespace))).To(Succeed())

		for index := range claims.Items {
			claim := &claims.Items[index]
			if claim.Status.Phase != corev1.ClaimBound {
				claim.Status.Phase = corev1.ClaimBound
				Expect(k8sClient.Status().Update(ctx, claim)).To(Succeed())
			}
		}

		pod := new(corev1.Pod)

		err = k8sClient.Get(ctx, key, pod)
		if err == nil && pod.Status.Phase != corev1.PodRunning {
			pod.Status.Phase = corev1.PodRunning
			pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
			Expect(k8sClient.Status().Update(ctx, pod)).To(Succeed())
		}

		current := new(workspacesv1alpha1.Workspace)
		Expect(k8sClient.Get(ctx, key, current)).To(Succeed())

		ready = meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionReady)
		if ready != nil && ready.Status == metav1.ConditionTrue {
			return
		}
	}

	Fail(fmt.Sprintf("the Workspace runtime did not become Ready: %+v", ready))
}

// withTestNeedyImage configures the needy executor image an executor
// Workspace needs.
func withTestNeedyImage(cfg *managerconfig.ManagerConfig) {
	cfg.Needy.Image = "registry.example.com/needy:test"
}
