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

// Package daemonctrl runs needy in each namespace that uses it: one daemon
// and its static runners and clients files. See ADR 0013.
package daemonctrl

import (
	"context"
	"fmt"
	"maps"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/needypod"
	"github.com/nekomeowww/rc/pkg/needy"
)

// secretConsumerNeedy marks the Secrets this controller creates, so the
// manager's Secret cache, which may be restricted to that label, keeps them.
const secretConsumerNeedy = "needy"

// Option configures a Reconciler.
type Option func(*Reconciler)

// WithManagerConfig supplies the validated configuration store shared with
// Workspaces. When set, each pass reads one immutable snapshot from store.
func WithManagerConfig(store *managerconfig.Store) Option {
	return func(r *Reconciler) {
		r.managerConfig = store
	}
}

// WithClock overrides the clock of grace-period decisions. It defaults to
// time.Now.
func WithClock(now func() time.Time) Option {
	return func(r *Reconciler) {
		if now != nil {
			r.now = now
		}
	}
}

// Reconciler runs needy in one namespace per request. The runners file names
// every executor Workspace; the clients file names the manager, whose token
// the manager generates before the daemon starts. The daemon scales to zero
// while no executor Workspace and no live Actor remain; its state volume
// stays.
//
// NOTICE: this controller is not built on reconcilex.New. Its request is a
// namespace, which has no object of rc's to own conditions or record a
// status, and reconcilex runs a phase table over such an object. It follows
// the same rules by hand: it reads from the cache, writes a child only when
// the fields rc sets differ, and requeues only at the end of a grace.
type Reconciler struct {
	client.Client

	Scheme        *runtime.Scheme
	Config        needypod.Config
	managerConfig *managerconfig.Store
	now           func() time.Time
}

// NewReconciler builds a namespace needy Reconciler.
func NewReconciler(c client.Client, scheme *runtime.Scheme, cfg needypod.Config, opts ...Option) *Reconciler {
	r := &Reconciler{
		Client: c,
		Scheme: scheme,
		Config: cfg,
		now:    time.Now,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}

	return r
}

// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services;persistentvolumeclaims;secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete

// Reconcile handles one namespace; the request name is always
// needypod.DaemonName.
func (r *Reconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	cfg := needypod.ResolveConfig(r.managerConfig, r.Config)
	if !cfg.IsEnabled() {
		return ctrl.Result{}, nil
	}

	namespace := request.Namespace
	now := r.now()

	demand, err := r.readDemand(ctx, namespace, now)
	if err != nil {
		return ctrl.Result{}, err
	}

	var deployment appsv1.Deployment

	err = r.Get(ctx, client.ObjectKey{Namespace: namespace, Name: needypod.DaemonName}, &deployment)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("get needy daemon Deployment %s/%s: %w", namespace, needypod.DaemonName, err)
		}

		if !demand.ShouldExist() {
			return ctrl.Result{}, nil
		}
	}

	err = r.ensureNamespace(ctx, namespace, cfg, demand)
	if err != nil {
		return ctrl.Result{}, err
	}

	if demand.ScaleDownAt.IsZero() {
		return ctrl.Result{}, nil
	}

	// NOTICE: deadline. The daemon scales to zero once the last ended
	// Actor's grace is over; the extra second wakes the pass after it.
	return ctrl.Result{RequeueAfter: demand.ScaleDownAt.Add(time.Second).Sub(now)}, nil
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	needyObjects := builder.WithPredicates(predicate.NewPredicateFuncs(func(object client.Object) bool {
		_, managed := object.GetLabels()[workspacesv1alpha1.NeedyComponentLabel]
		return managed
	}))
	daemonPods := builder.WithPredicates(predicate.NewPredicateFuncs(func(object client.Object) bool {
		return object.GetLabels()[workspacesv1alpha1.NeedyComponentLabel] == needypod.ComponentDaemon.String()
	}))

	return ctrl.NewControllerManagedBy(mgr).
		Named("workspaces-needy").
		Watches(&workspacesv1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(namespaceRequest)).
		Watches(&workspacesv1alpha1.Actor{}, handler.EnqueueRequestsFromMapFunc(namespaceRequest)).
		Watches(&appsv1.Deployment{}, handler.EnqueueRequestsFromMapFunc(namespaceRequest), needyObjects).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(namespaceRequest), daemonPods).
		Complete(r)
}

func (r *Reconciler) ensureNamespace(ctx context.Context, namespace string, cfg needypod.Config, demand needypod.DaemonDemand) error {
	runners := make([]needy.StaticRunner, 0, len(demand.Executors))

	for i := range demand.Executors {
		runner, err := r.ensureExecutorCredential(ctx, &demand.Executors[i])
		if err != nil {
			return err
		}

		runners = append(runners, runner)
	}

	controllerClient, err := r.ensureControllerClient(ctx, namespace)
	if err != nil {
		return err
	}

	err = r.ensureFilesSecret(ctx, namespace, runners, []needy.StaticClient{controllerClient})
	if err != nil {
		return err
	}

	if cfg.DaemonStorageClass != "" {
		err = r.ensureStateClaim(ctx, namespace, cfg)
		if err != nil {
			return err
		}
	}

	err = r.ensureDaemon(ctx, namespace, cfg, demand.DesiredReplicas())
	if err != nil {
		return err
	}

	err = r.ensureService(ctx, namespace)
	if err != nil {
		return err
	}

	if cfg.NetworkPolicies {
		return r.ensureNetworkPolicies(ctx, namespace, cfg)
	}

	return nil
}

// readDemand lists, from the cache, what the namespace needs from needy.
func (r *Reconciler) readDemand(ctx context.Context, namespace string, now time.Time) (needypod.DaemonDemand, error) {
	var workspaces workspacesv1alpha1.WorkspaceList

	err := r.List(ctx, &workspaces, client.InNamespace(namespace))
	if err != nil {
		return needypod.DaemonDemand{}, fmt.Errorf("list Workspaces in namespace %s: %w", namespace, err)
	}

	var actors workspacesv1alpha1.ActorList

	err = r.List(ctx, &actors, client.InNamespace(namespace))
	if err != nil {
		return needypod.DaemonDemand{}, fmt.Errorf("list Actors in namespace %s: %w", namespace, err)
	}

	return needypod.NewDaemonDemand(workspaces.Items, actors.Items, now), nil
}

// ensureExecutorCredential keeps one credential per executor Workspace. The
// Workspace owns its Secret, and the daemon learns only its hash.
func (r *Reconciler) ensureExecutorCredential(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (needy.StaticRunner, error) {
	secret := &corev1.Secret{
		Namespace: workspace.Namespace,
		Name:      needypod.ExecutorSecretName(workspace.Name),
	}

	err := r.apply(ctx, secret, func() error {
		if secret.Labels == nil {
			secret.Labels = make(map[string]string)
		}

		secret.Labels[workspacesv1alpha1.NeedyComponentLabel] = needypod.ComponentExecutor.String()
		secret.Labels[workspacesv1alpha1.NeedyWorkspaceLabel] = workspace.Name
		secret.Labels[metadata.LabelSecretConsumer] = secretConsumerNeedy
		// A credential from before plain secrets is replaced, which also
		// moves the runner to the new form.
		if !needy.IsSecret(string(secret.Data[needypod.CredentialKey])) {
			credential, err := needy.NewSecret()
			if err != nil {
				return err
			}

			secret.Data = map[string][]byte{needypod.CredentialKey: []byte(credential)}
		}

		return controllerutil.SetOwnerReference(workspace, secret, r.Scheme)
	})
	if err != nil {
		return needy.StaticRunner{}, fmt.Errorf("ensure needy executor credential of Workspace %s: %w", workspace.Name, err)
	}

	labels := map[string]string{workspacesv1alpha1.NeedyWorkspaceLabel: workspace.Name}
	maps.Copy(labels, workspace.Spec.Needy.Executor.Labels)

	return needy.StaticRunner{
		Name:           needypod.WorkspaceRunnerName(workspace.Name),
		CredentialHash: needy.Hash(string(secret.Data[needypod.CredentialKey])),
		Roles:          []needy.Role{needy.RoleExecutor},
		Labels:         labels,
	}, nil
}

// ensureControllerClient keeps the manager's static admin token in a Secret
// that only the manager reads, and returns its clients file entry.
func (r *Reconciler) ensureControllerClient(ctx context.Context, namespace string) (needy.StaticClient, error) {
	secret := &corev1.Secret{
		Namespace: namespace,
		Name:      needypod.ClientSecretName,
	}

	err := r.apply(ctx, secret, func() error {
		secret.Labels = map[string]string{
			workspacesv1alpha1.NeedyComponentLabel: needypod.ComponentClient.String(),
			metadata.LabelSecretConsumer:           secretConsumerNeedy,
		}

		if !needy.IsSecret(string(secret.Data[needypod.ClientTokenKey])) {
			token, err := needy.NewSecret()
			if err != nil {
				return err
			}

			secret.Data = map[string][]byte{needypod.ClientTokenKey: []byte(token)}
		}

		return nil
	})
	if err != nil {
		return needy.StaticClient{}, fmt.Errorf("ensure needy client Secret %s/%s: %w", namespace, needypod.ClientSecretName, err)
	}

	return needy.StaticClient{
		Name:      needypod.ControllerClientName,
		Access:    needy.AccessAdmin,
		TokenHash: needy.Hash(string(secret.Data[needypod.ClientTokenKey])),
	}, nil
}

// ensureFilesSecret writes the daemon's runners and clients files. They hold
// only hashes, and the daemon reloads them when they change.
func (r *Reconciler) ensureFilesSecret(ctx context.Context, namespace string, runners []needy.StaticRunner, clients []needy.StaticClient) error {
	runnersFile, err := needy.RunnersFile(runners)
	if err != nil {
		return err
	}

	clientsFile, err := needy.ClientsFile(clients)
	if err != nil {
		return err
	}

	secret := &corev1.Secret{
		Namespace: namespace,
		Name:      needypod.FilesSecretName,
	}

	err = r.apply(ctx, secret, func() error {
		secret.Labels = map[string]string{
			workspacesv1alpha1.NeedyComponentLabel: needypod.ComponentDaemon.String(),
			metadata.LabelSecretConsumer:           secretConsumerNeedy,
		}
		secret.Data = map[string][]byte{
			needypod.RunnersFileKey: runnersFile,
			needypod.ClientsFileKey: clientsFile,
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("ensure needy daemon files Secret %s/%s: %w", namespace, needypod.FilesSecretName, err)
	}

	return nil
}

// ensureStateClaim creates the daemon's state claim once. A claim's spec is
// immutable, so an existing one is kept as it is.
func (r *Reconciler) ensureStateClaim(ctx context.Context, namespace string, cfg needypod.Config) error {
	key := client.ObjectKey{Namespace: namespace, Name: needypod.StateClaimName}

	err := r.Get(ctx, key, &corev1.PersistentVolumeClaim{})
	if err == nil {
		return nil
	}

	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get needy daemon state claim %s: %w", key, err)
	}

	err = client.IgnoreAlreadyExists(r.Create(ctx, needypod.StateClaim(namespace, cfg.DaemonStorageClass)))
	if err != nil {
		return fmt.Errorf("create needy daemon state claim %s: %w", key, err)
	}

	return nil
}

func (r *Reconciler) ensureDaemon(ctx context.Context, namespace string, cfg needypod.Config, replicas int32) error {
	deployment := &appsv1.Deployment{
		Namespace: namespace,
		Name:      needypod.DaemonName,
	}

	err := r.apply(ctx, deployment, func() error {
		desired := needypod.DaemonDeploymentSpec(cfg, replicas)
		deployment.Labels = map[string]string{workspacesv1alpha1.NeedyComponentLabel: needypod.ComponentDaemon.String()}
		deployment.Spec.Replicas = desired.Replicas
		deployment.Spec.Strategy = desired.Strategy
		deployment.Spec.Selector = desired.Selector
		deployment.Spec.Template = desired.Template

		return nil
	})
	if err != nil {
		return fmt.Errorf("ensure needy daemon Deployment %s/%s: %w", namespace, needypod.DaemonName, err)
	}

	return nil
}

func (r *Reconciler) ensureService(ctx context.Context, namespace string) error {
	service := &corev1.Service{
		Namespace: namespace,
		Name:      needypod.DaemonName,
	}

	err := r.apply(ctx, service, func() error {
		desired := needypod.DaemonServiceSpec()
		service.Labels = map[string]string{workspacesv1alpha1.NeedyComponentLabel: needypod.ComponentDaemon.String()}
		service.Spec.Selector = desired.Selector
		service.Spec.Ports = desired.Ports

		return nil
	})
	if err != nil {
		return fmt.Errorf("ensure needy daemon Service %s/%s: %w", namespace, needypod.DaemonName, err)
	}

	return nil
}

func (r *Reconciler) ensureNetworkPolicies(ctx context.Context, namespace string, cfg needypod.Config) error {
	for _, desired := range needypod.NamespacePolicies(cfg, namespace) {
		policy := &networkingv1.NetworkPolicy{
			Namespace: namespace,
			Name:      desired.Name,
		}

		err := r.apply(ctx, policy, func() error {
			policy.Labels = desired.Labels
			policy.Spec = desired.Spec

			return nil
		})
		if err != nil {
			return fmt.Errorf("ensure NetworkPolicy %s/%s: %w", namespace, desired.Name, err)
		}
	}

	return nil
}

// apply reads obj from the cache and creates it, or patches it, so that it
// holds what mutate sets. It writes nothing when every field mutate sets
// already holds that value.
//
// NOTICE: the comparison is equality.Semantic.DeepDerivative, which ignores
// fields that mutate leaves at their zero value. Fields the API server
// defaults (for example in a Pod template) therefore do not cause a patch
// on every pass. A field rc sets to its zero value over a non-zero one is
// not seen; mutate never does that today.
func (r *Reconciler) apply(ctx context.Context, obj client.Object, mutate func() error) error {
	err := r.Get(ctx, client.ObjectKeyFromObject(obj), obj)
	if apierrors.IsNotFound(err) {
		err = mutate()
		if err != nil {
			return err
		}

		err = r.Create(ctx, obj)
		if err != nil {
			return fmt.Errorf("create %T %s: %w", obj, client.ObjectKeyFromObject(obj), err)
		}

		return nil
	}

	if err != nil {
		return fmt.Errorf("get %T %s: %w", obj, client.ObjectKeyFromObject(obj), err)
	}

	before, ok := obj.DeepCopyObject().(client.Object)
	if !ok {
		return fmt.Errorf("deep copy %T", obj)
	}

	err = mutate()
	if err != nil {
		return err
	}

	if equality.Semantic.DeepDerivative(obj, before) {
		return nil
	}

	err = r.Patch(ctx, obj, client.MergeFrom(before))
	if err != nil {
		return fmt.Errorf("patch %T %s: %w", obj, client.ObjectKeyFromObject(obj), err)
	}

	return nil
}

func namespaceRequest(_ context.Context, object client.Object) []reconcile.Request {
	return []reconcile.Request{
		{
			Namespace: object.GetNamespace(),
			Name:      needypod.DaemonName,
		},
	}
}
