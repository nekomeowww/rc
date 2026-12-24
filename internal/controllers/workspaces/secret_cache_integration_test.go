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
	"net/http"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	workspacectrl "github.com/nekomeowww/rc/internal/controllers/workspaces/workspace"
	"github.com/nekomeowww/rc/internal/models/workspaceexecs"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces"
)

const unrelatedSecret = "unrelated"

// secretRequestRecorder records the Secret requests a manager sends to the
// API server, through every transport the manager builds.
type secretRequestRecorder struct {
	mu       sync.Mutex
	requests []*http.Request
}

func (r *secretRequestRecorder) wrap(base http.RoundTripper) http.RoundTripper {
	return roundTripperFunc(func(req *http.Request) (*http.Response, error) {
		if strings.Contains(req.URL.Path, "/secrets") {
			r.mu.Lock()
			r.requests = append(r.requests, req.Clone(req.Context()))
			r.mu.Unlock()
		}

		return base.RoundTrip(req)
	})
}

func (r *secretRequestRecorder) recorded() []*http.Request {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]*http.Request(nil), r.requests...)
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// The manager in this suite filters its Secret cache as cmd/rc-manager does,
// so these scenarios prove that the Workspace controller never caches or
// reads a Secret it has no business with, labels the user Secrets it reads,
// and still wakes when a labeled Secret it references appears.
var _ = Describe("Workspace controller with a label-filtered Secret cache", Ordered, func() {
	var (
		namespace string
		mgr       ctrl.Manager
		recorder  *secretRequestRecorder
	)

	dependenciesReady := func(name string) func(g Gomega) *metav1.Condition {
		return func(g Gomega) *metav1.Condition {
			current := new(workspacesv1alpha1.Workspace)
			g.Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, current)).To(Succeed())

			return meta.FindStatusCondition(current.Status.Conditions, workspacesv1alpha1.WorkspaceConditionDependenciesReady)
		}
	}

	newWorkspace := func(name string, secretNames ...string) *workspacesv1alpha1.Workspace {
		ws := &workspacesv1alpha1.Workspace{
			Name:      name,
			Namespace: namespace,
			Spec: workspacesv1alpha1.WorkspaceSpec{
				Image:   testRuntimeImage,
				Storage: &workspacesv1alpha1.PersistentStorageSpec{Size: resource.MustParse("1Gi")},
			},
		}

		for _, secretName := range secretNames {
			ws.Spec.SecretRefs = append(ws.Spec.SecretRefs, workspacesv1alpha1.LocalReference{Name: secretName})
		}

		return ws
	}

	BeforeAll(func() {
		mgrScheme := runtime.NewScheme()
		Expect(clientgoscheme.AddToScheme(mgrScheme)).To(Succeed())
		Expect(resourcev1.AddToScheme(mgrScheme)).To(Succeed())
		Expect(configsv1alpha1.AddToScheme(mgrScheme)).To(Succeed())
		Expect(repositoriesv1alpha1.AddToScheme(mgrScheme)).To(Succeed())
		Expect(workspacesv1alpha1.AddToScheme(mgrScheme)).To(Succeed())

		ns := &corev1.Namespace{GenerateName: "secret-cache-"}
		Expect(k8sClient.Create(ctx, ns)).To(Succeed())
		namespace = ns.Name
		DeferCleanup(func() { Expect(k8sClient.Delete(ctx, ns)).To(Succeed()) })

		recorder = new(secretRequestRecorder)
		mgrCfg := rest.CopyConfig(cfg)
		mgrCfg.WrapTransport = recorder.wrap

		var err error

		mgr, err = ctrl.NewManager(mgrCfg, ctrl.Options{
			Scheme:  mgrScheme,
			Metrics: metricsserver.Options{BindAddress: "0"},
			Cache: cache.Options{
				DefaultNamespaces: map[string]cache.Config{namespace: {}},
				ByObject: map[client.Object]cache.ByObject{
					&corev1.Secret{}: {Label: configobj.SecretCacheSelector()},
				},
			},
			Controller: config.Controller{SkipNameValidation: new(true)},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(mgr.GetFieldIndexer().IndexField(ctx, &workspacesv1alpha1.WorkspaceExec{}, workspaceexecs.TargetIndex, workspaceexecs.ExtractTargetNames)).To(Succeed())

		reconciler := &workspacectrl.WorkspaceReconciler{
			Client: mgr.GetClient(),
			Scheme: mgr.GetScheme(),
			Config: mustTestManagerConfigStore(),
		}
		Expect(reconciler.SetupWithManager(mgr)).To(Succeed())

		mgrCtx, stopMgr := context.WithCancel(ctx)
		mgrDone := make(chan error, 1)

		go func() {
			mgrDone <- mgr.Start(mgrCtx)
		}()

		DeferCleanup(func() {
			stopMgr()
			Eventually(mgrDone, 10*time.Second).Should(Receive(BeNil()))
		})
	})

	It("labels a referenced user Secret the cache cannot see and resolves the Workspace", func() {
		Expect(k8sClient.Create(ctx, &corev1.Secret{
			Name:      "mounted",
			Namespace: namespace,
			Data:      map[string][]byte{"config": []byte("value")},
		})).To(Succeed())
		Expect(k8sClient.Create(ctx, newWorkspace("mounts", "mounted"))).To(Succeed())

		Eventually(dependenciesReady("mounts"), 10*time.Second, 100*time.Millisecond).Should(And(
			Not(BeNil()),
			HaveField("Status", metav1.ConditionTrue),
		))

		secret := new(corev1.Secret)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "mounted"}, secret)).To(Succeed())
		Expect(secret.Labels).To(HaveKeyWithValue(metadata.LabelSecretConsumer, configobj.SecretConsumerWorkspaces))
		Expect(secret.Data).To(HaveKeyWithValue("config", []byte("value")), "labeling never changes the data")
	})

	It("wakes a Workspace when a labeled Secret it references appears", func() {
		Expect(k8sClient.Create(ctx, newWorkspace("waits", "late"))).To(Succeed())

		Eventually(dependenciesReady("waits"), 10*time.Second, 100*time.Millisecond).Should(And(
			Not(BeNil()),
			HaveField("Reason", workspaceobj.ReasonSecretNotFound),
		))

		Expect(k8sClient.Create(ctx, &corev1.Secret{
			Name:      "late",
			Namespace: namespace,
			Labels:    map[string]string{metadata.LabelSecretConsumer: configobj.SecretConsumerWorkspaces},
		})).To(Succeed())

		// The missing-Secret recheck is a minute away, so only the watch of
		// the labeled Secret can make this happen in time.
		Eventually(dependenciesReady("waits"), 10*time.Second, 100*time.Millisecond).Should(HaveField("Status", metav1.ConditionTrue))
	})

	It("never caches or reads an unrelated unlabeled Secret", func() {
		Expect(k8sClient.Create(ctx, &corev1.Secret{
			Name:      unrelatedSecret,
			Namespace: namespace,
			Data:      map[string][]byte{"password": []byte("value")},
		})).To(Succeed())
		Expect(k8sClient.Create(ctx, newWorkspace("bystander"))).To(Succeed())

		Eventually(dependenciesReady("bystander"), 10*time.Second, 100*time.Millisecond).Should(And(
			Not(BeNil()),
			HaveField("Status", metav1.ConditionTrue),
		))

		Consistently(func(g Gomega) {
			cached := new(corev1.Secret)
			err := mgr.GetCache().Get(ctx, client.ObjectKey{Namespace: namespace, Name: unrelatedSecret}, cached)
			g.Expect(apierrors.IsNotFound(err)).To(BeTrue(), "the cache must not hold the Secret, got %v", err)
		}, 2*time.Second, 200*time.Millisecond).Should(Succeed())

		requests := recorder.recorded()
		Expect(requests).NotTo(BeEmpty(), "the manager watches labeled Secrets")

		for _, req := range requests {
			Expect(req.URL.Path).NotTo(HaveSuffix("/secrets/"+unrelatedSecret), "%s %s", req.Method, req.URL)

			if strings.HasSuffix(req.URL.Path, "/secrets") && req.Method == http.MethodGet {
				Expect(req.URL.Query().Get("labelSelector")).To(Equal(metadata.LabelSecretConsumer), "every Secret list and watch selects by the label: %s", req.URL)
			}
		}

		secret := new(corev1.Secret)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: unrelatedSecret}, secret)).To(Succeed())
		Expect(secret.Labels).NotTo(HaveKey(metadata.LabelSecretConsumer), "rc labels only the Secrets it reads")
	})
})
