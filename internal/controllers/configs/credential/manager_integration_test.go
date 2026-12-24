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

package credentialctrl_test

import (
	"context"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	credentialctrl "github.com/nekomeowww/rc/internal/controllers/configs/credential"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
)

// The manager in this suite filters its Secret cache by
// metadata.LabelSecretConsumer, as the rc manager may, so these scenarios
// prove that a Credential finds and labels a Secret its cache cannot see.
var _ = Describe("Credential controller with a label-filtered Secret cache", Ordered, func() {
	const namespace = "credential-cache"

	var (
		mgrCtx    context.Context
		mgrCancel context.CancelFunc
	)

	readyOf := func(name string) func(g Gomega) *metav1.Condition {
		return func(g Gomega) *metav1.Condition {
			got := new(configsv1alpha1.Credential)
			g.Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: name}, got)).To(Succeed())

			return meta.FindStatusCondition(got.Status.Conditions, configsv1alpha1.CredentialConditionReady)
		}
	}

	bearer := func(name, secretName, key string) *configsv1alpha1.Credential {
		return &configsv1alpha1.Credential{
			Name:      name,
			Namespace: namespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeHTTPBearerToken,
				HTTPBearerToken: &configsv1alpha1.HTTPBearerTokenCredential{
					TokenRef: configsv1alpha1.SecretKeyReference{
						Name: secretName,
						Key:  key,
					},
				},
			},
		}
	}

	BeforeAll(func() {
		Expect(k8sClient.Create(ctx, &corev1.Namespace{Name: namespace})).To(Succeed())

		consumer, err := labels.NewRequirement(metadata.LabelSecretConsumer, selection.Exists, nil)
		Expect(err).NotTo(HaveOccurred())

		mgr, err := ctrl.NewManager(cfg, ctrl.Options{
			Scheme:                 scheme.Scheme,
			Metrics:                metricsserver.Options{BindAddress: "0"},
			HealthProbeBindAddress: "0",
			Controller:             config.Controller{SkipNameValidation: ptr.To(true)},
			Cache: cache.Options{
				ByObject: map[client.Object]cache.ByObject{
					&corev1.Secret{}: {
						Label: labels.NewSelector().Add(*consumer),
					},
				},
			},
		})
		Expect(err).NotTo(HaveOccurred())
		Expect(credentialctrl.SetupWithManager(mgr)).To(Succeed())

		mgrCtx, mgrCancel = context.WithCancel(ctx) //nolint:fatcontext // BeforeAll owns the manager context

		go func() {
			defer GinkgoRecover()

			Expect(mgr.Start(mgrCtx)).To(Succeed())
		}()
	})

	AfterAll(func() {
		mgrCancel()
	})

	It("labels an unlabeled Secret the cache cannot see and becomes Ready", func() {
		Expect(k8sClient.Create(ctx, &corev1.Secret{
			Name:      "hidden",
			Namespace: namespace,
			Data:      map[string][]byte{"token": []byte("value")},
		})).To(Succeed())
		Expect(k8sClient.Create(ctx, bearer("hidden", "hidden", "token"))).To(Succeed())

		Eventually(readyOf("hidden")).Should(And(
			Not(BeNil()),
			HaveField("Status", metav1.ConditionTrue),
		))

		secret := new(corev1.Secret)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "hidden"}, secret)).To(Succeed())
		Expect(secret.Labels).To(HaveKeyWithValue(metadata.LabelSecretConsumer, configobj.SecretConsumerCredentials))
	})

	It("wakes on a Secret update through the field index and becomes Ready", func() {
		Expect(k8sClient.Create(ctx, &corev1.Secret{
			Name:      "late-key",
			Namespace: namespace,
			Labels:    map[string]string{metadata.LabelSecretConsumer: configobj.SecretConsumerCredentials},
			Data:      map[string][]byte{"other": []byte("value")},
		})).To(Succeed())
		Expect(k8sClient.Create(ctx, bearer("late-key", "late-key", "token"))).To(Succeed())

		Eventually(readyOf("late-key")).Should(And(
			Not(BeNil()),
			HaveField("Reason", configsv1alpha1.CredentialReasonSecretKeyNotFound),
		))

		secret := new(corev1.Secret)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "late-key"}, secret)).To(Succeed())
		secret.Data["token"] = []byte("value")
		Expect(k8sClient.Update(ctx, secret)).To(Succeed())

		Eventually(readyOf("late-key")).Should(HaveField("Status", metav1.ConditionTrue))
	})
})
