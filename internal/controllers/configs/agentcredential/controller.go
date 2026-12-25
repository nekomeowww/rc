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

// Package agentcredentialctrl reconciles AgentCredentials: it reports whether the
// Secrets an AgentCredential references are ready, and labels them for the rc
// Secret cache.
package agentcredentialctrl

import (
	"context"
	"fmt"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	"github.com/nekomeowww/rc/internal/controllers/configs/secretsready"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// Name is the controller name.
const Name = "agentcredential"

// SecretNameIndex indexes AgentCredentials by the names of the Secrets they
// reference, so a Secret event enqueues only the AgentCredentials that use it.
var SecretNameIndex = reconcilex.FieldIndex[*configsv1alpha1.AgentCredential]{
	Field:   "spec.secretNames",
	Extract: secretNames,
}

var conditions = &reconcilex.ConditionSet{
	Ready:       configsv1alpha1.CredentialConditionReady,
	ReadyReason: configsv1alpha1.CredentialReasonReady,
	Types: []*reconcilex.ConditionType{
		{
			Name:              configsv1alpha1.CredentialConditionSecretsReady,
			CountsTowardReady: true,
		},
	},
}

// NewController builds the reconcilex Controller of AgentCredentials: its
// condition set and phase table.
func NewController() (*reconcilex.Controller[*configsv1alpha1.AgentCredential, *secretsready.State[*configsv1alpha1.AgentCredential]], error) {
	secretsReady, err := secretsready.NewPhase[*configsv1alpha1.AgentCredential]()(secretsready.NewPhaseParams{})
	if err != nil {
		return nil, err
	}

	return reconcilex.NewController[*configsv1alpha1.AgentCredential, *secretsready.State[*configsv1alpha1.AgentCredential]](
		conditions,
		func(c *configsv1alpha1.AgentCredential) *[]metav1.Condition { return &c.Status.Conditions },
		secretsready.NewState(secretRefs),
		[]*reconcilex.Phase[*secretsready.State[*configsv1alpha1.AgentCredential]]{
			// SecretsReady observes the referenced Secrets in the cache and
			// labels the ones without the rc cache label.
			{Owns: configsv1alpha1.CredentialConditionSecretsReady, Handler: secretsReady},
		},
	), nil
}

// Reconciler reconciles AgentCredentials.
type Reconciler struct {
	runner *reconcilex.Reconciler[*configsv1alpha1.AgentCredential]
}

// New checks the phase table and returns the Reconciler.
func New(kube *reconcilex.Kube, opts ...reconcilex.Option) (*Reconciler, error) {
	table, err := NewController()
	if err != nil {
		return nil, err
	}

	runner, err := reconcilex.New(Name, kube, table, opts...)
	if err != nil {
		return nil, err
	}

	return &Reconciler{runner: runner}, nil
}

// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=agentcredentials,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=agentcredentials/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=configs.rc.ayaka.io,resources=agentcredentials/finalizers,verbs=update
// +kubebuilder:rbac:groups="",resources=secrets,verbs=get;list;watch;patch

// Reconcile runs one pass over an AgentCredential.
func (r *Reconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	return r.runner.Reconcile(ctx, req)
}

// SetupWithManager registers the field index, builds the Reconciler, and
// registers it with mgr.
func SetupWithManager(mgr ctrl.Manager) error {
	ctx := context.Background()

	err := SecretNameIndex.Register(ctx, mgr)
	if err != nil {
		return err
	}

	r, err := New(reconcilex.NewKube(
		mgr.GetClient(),
		reconcilex.WithLiveReader(mgr.GetAPIReader()),
		reconcilex.WithScheme(mgr.GetScheme()),
	), reconcilex.WithManagerHooks(mgr))
	if err != nil {
		return err
	}

	err = ctrl.NewControllerManagedBy(mgr).
		For(&configsv1alpha1.AgentCredential{}).
		Watches(&corev1.Secret{}, handler.EnqueueRequestsFromMapFunc(SecretNameIndex.EnqueueMapper(
			mgr.GetClient(),
			func() client.ObjectList { return &configsv1alpha1.AgentCredentialList{} },
			nil,
		))).
		Named(Name).
		Complete(r)
	if err != nil {
		return fmt.Errorf("set up controller %s: %w", Name, err)
	}

	return nil
}

var _ reconcile.Reconciler = (*Reconciler)(nil)
