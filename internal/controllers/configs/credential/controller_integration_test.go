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
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/selection"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	credentialctrl "github.com/nekomeowww/rc/internal/controllers/configs/credential"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	credentialTestHTTPSecretName   = "git-http"
	credentialTestKnownHostsKey    = "known_hosts"
	credentialTestSSHPrivateKeyKey = "ssh-privatekey"
	credentialTestSSHSecretName    = "git-ssh"
	credentialTestTokenKey         = "token"
)

var _ = Describe("Credential Controller", func() {
	Context("When reconciling a resource", func() {
		const (
			resourceName      = "test-resource"
			resourceNamespace = suiteNamespace
		)

		ctx := context.Background()

		typeNamespacedName := types.NamespacedName{
			Name:      resourceName,
			Namespace: resourceNamespace,
		}
		credential := &configsv1alpha1.Credential{}

		BeforeEach(func() {
			By("creating the custom resource for the Kind Credential")

			err := k8sClient.Get(ctx, typeNamespacedName, credential)
			if err != nil && errors.IsNotFound(err) {
				resource := &configsv1alpha1.Credential{
					Name:      resourceName,
					Namespace: resourceNamespace,
					Spec: configsv1alpha1.CredentialSpec{
						Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
						SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
							PrivateKeyRef: configsv1alpha1.SecretKeyReference{
								Name: credentialTestSSHSecretName,
								Key:  credentialTestSSHPrivateKeyKey,
							},
							KnownHostsRef: configsv1alpha1.SecretKeyReference{
								Name: credentialTestSSHSecretName,
								Key:  credentialTestKnownHostsKey,
							},
						},
					},
				}
				Expect(k8sClient.Create(ctx, resource)).To(Succeed())
			}
		})

		AfterEach(func() {
			resource := &configsv1alpha1.Credential{}
			err := k8sClient.Get(ctx, typeNamespacedName, resource)
			Expect(err).NotTo(HaveOccurred())

			By("Cleanup the specific resource instance Credential")
			Expect(k8sClient.Delete(ctx, resource)).To(Succeed())
		})
		It("should successfully reconcile the resource", func() {
			By("Reconciling the created resource")

			controllerReconciler, err := credentialctrl.New(reconcilex.NewKube(
				k8sClient,
				reconcilex.WithScheme(k8sClient.Scheme()),
			))
			Expect(err).NotTo(HaveOccurred())

			_, err = controllerReconciler.Reconcile(ctx, reconcile.Request{
				NamespacedName: typeNamespacedName,
			})
			Expect(err).NotTo(HaveOccurred())

			persisted := &configsv1alpha1.Credential{}
			Expect(k8sClient.Get(ctx, typeNamespacedName, persisted)).To(Succeed())
			Expect(persisted.Spec.Type).To(Equal(configsv1alpha1.CredentialTypeSSHPrivateKey))
			Expect(persisted.Spec.SSHPrivateKey).NotTo(BeNil())
			Expect(persisted.Spec.SSHPrivateKey.PrivateKeyRef).To(Equal(configsv1alpha1.SecretKeyReference{
				Name: credentialTestSSHSecretName,
				Key:  credentialTestSSHPrivateKeyKey,
			}))
			Expect(persisted.Spec.SSHPrivateKey.KnownHostsRef).To(Equal(configsv1alpha1.SecretKeyReference{
				Name: credentialTestSSHSecretName,
				Key:  credentialTestKnownHostsKey,
			}))

			// ROOT CAUSE:
			//
			// This spec checked only that the spec survived the pass, so a
			// reconciler that returned without setting any condition passed.
			//
			// It now checks the outcome: the referenced Secret does not
			// exist, so SecretsReady and Ready are False.
			secretsReady := meta.FindStatusCondition(persisted.Status.Conditions, configsv1alpha1.CredentialConditionSecretsReady)
			Expect(secretsReady).NotTo(BeNil())
			Expect(secretsReady.Status).To(Equal(metav1.ConditionFalse))
			Expect(secretsReady.Reason).To(Equal(configsv1alpha1.CredentialReasonSecretNotFound))
			Expect(meta.IsStatusConditionFalse(persisted.Status.Conditions, configsv1alpha1.CredentialConditionReady)).To(BeTrue())
		})
	})

	It("accepts each supported credential type with its matching payload", func() {
		credentials := []*configsv1alpha1.Credential{
			{
				Name: "http-basic", Namespace: suiteNamespace,
				Spec: configsv1alpha1.CredentialSpec{
					Type: configsv1alpha1.CredentialTypeHTTPBasicAuth,
					HTTPBasicAuth: &configsv1alpha1.HTTPBasicAuthCredential{
						Username: "git",
						PasswordRef: configsv1alpha1.SecretKeyReference{
							Name: credentialTestHTTPSecretName,
							Key:  credentialTestTokenKey,
						},
					},
				},
			},
			{
				Name: "http-bearer", Namespace: suiteNamespace,
				Spec: configsv1alpha1.CredentialSpec{
					Type: configsv1alpha1.CredentialTypeHTTPBearerToken,
					HTTPBearerToken: &configsv1alpha1.HTTPBearerTokenCredential{
						TokenRef: configsv1alpha1.SecretKeyReference{
							Name: credentialTestHTTPSecretName,
							Key:  credentialTestTokenKey,
						},
					},
				},
			},
			{
				Name: "http-headers", Namespace: suiteNamespace,
				Spec: configsv1alpha1.CredentialSpec{
					Type: configsv1alpha1.CredentialTypeHTTPHeaders,
					HTTPHeaders: &configsv1alpha1.HTTPHeadersCredential{
						Headers: []configsv1alpha1.HTTPHeader{
							{
								Name: "X-Internal-Token",
								ValueRef: configsv1alpha1.SecretKeyReference{
									Name: credentialTestHTTPSecretName,
									Key:  credentialTestTokenKey,
								},
							},
						},
					},
				},
			},
		}

		for _, credential := range credentials {
			Expect(k8sClient.Create(ctx, credential)).To(Succeed())
			Expect(k8sClient.Delete(ctx, credential)).To(Succeed())
		}
	})

	It("rejects an unsupported credential type", func() {
		credential := &configsv1alpha1.Credential{
			Name:      "unsupported-type",
			Namespace: suiteNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: "Password",
				HTTPBasicAuth: &configsv1alpha1.HTTPBasicAuthCredential{
					Username: "git",
					PasswordRef: configsv1alpha1.SecretKeyReference{
						Name: "password",
						Key:  "password",
					},
				},
			},
		}

		Expect(k8sClient.Create(ctx, credential)).NotTo(Succeed())
	})

	It("rejects a credential payload that does not match its type", func() {
		credential := &configsv1alpha1.Credential{
			Name:      "mismatched-payload",
			Namespace: suiteNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeHTTPBearerToken,
				SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
					PrivateKeyRef: configsv1alpha1.SecretKeyReference{
						Name: credentialTestSSHSecretName,
						Key:  credentialTestSSHPrivateKeyKey,
					},
					KnownHostsRef: configsv1alpha1.SecretKeyReference{
						Name: credentialTestSSHSecretName,
						Key:  credentialTestKnownHostsKey,
					},
				},
			},
		}

		Expect(k8sClient.Create(ctx, credential)).NotTo(Succeed())
	})

	It("requires trusted host keys for an SSH private key", func() {
		credential := &configsv1alpha1.Credential{
			Name: "ssh-without-known-hosts", Namespace: suiteNamespace,
			Spec: configsv1alpha1.CredentialSpec{
				Type: configsv1alpha1.CredentialTypeSSHPrivateKey,
				SSHPrivateKey: &configsv1alpha1.SSHPrivateKeyCredential{
					PrivateKeyRef: configsv1alpha1.SecretKeyReference{
						Name: credentialTestSSHSecretName,
						Key:  credentialTestSSHPrivateKeyKey,
					},
				},
			},
		}

		Expect(k8sClient.Create(ctx, credential)).NotTo(Succeed())
	})
})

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
					&corev1.Event{}: {
						Field: volumeclaim.WarningEventCacheSelector(),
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

		Eventually(readyOf("hidden"), 10*time.Second, 100*time.Millisecond).Should(And(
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

		Eventually(readyOf("late-key"), 10*time.Second, 100*time.Millisecond).Should(And(
			Not(BeNil()),
			HaveField("Reason", configsv1alpha1.CredentialReasonSecretKeyNotFound),
		))

		secret := new(corev1.Secret)
		Expect(k8sClient.Get(ctx, client.ObjectKey{Namespace: namespace, Name: "late-key"}, secret)).To(Succeed())
		secret.Data["token"] = []byte("value")
		Expect(k8sClient.Update(ctx, secret)).To(Succeed())

		Eventually(readyOf("late-key"), 10*time.Second, 100*time.Millisecond).Should(HaveField("Status", metav1.ConditionTrue))
	})
})
