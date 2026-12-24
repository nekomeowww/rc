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
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	credentialctrl "github.com/nekomeowww/rc/internal/controllers/configs/credential"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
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
