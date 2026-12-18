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

package needy

import (
	"context"
	"fmt"
	"maps"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/needypod"
	workspaceobj "github.com/nekomeowww/rc/internal/objects/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

// needyDaemonGrace keeps the daemon running after the last Actor ended, so
// its run's logs and report can be read. They are lost when the daemon stops
// unless its state is on a volume.
const needyDaemonGrace = 10 * time.Minute

// ReconcilerOption configures a namespace needy Reconciler.
type ReconcilerOption func(*Reconciler)

// WithManagerConfig supplies the validated configuration store shared with
// Workspaces. When set, each reconcile reads one immutable snapshot from store.
func WithManagerConfig(store *managerconfig.Store) ReconcilerOption {
	return func(r *Reconciler) {
		r.managerConfig = store
	}
}

// WithClock overrides the clock used for grace-period calculations (defaults to time.Now).
func WithClock(now func() time.Time) ReconcilerOption {
	return func(r *Reconciler) {
		if now != nil {
			r.now = now
		}
	}
}

// Reconciler runs needy in each namespace that uses it: one daemon and
// its static runners and clients files. The runners file names every
// executor Workspace; the clients file names the manager, whose token the
// manager generates before the daemon starts. The daemon scales to zero
// while no executor Workspace and no live Actor remain; its state volume
// stays.
type Reconciler struct {
	client.Client

	Scheme        *runtime.Scheme
	Config        Config
	managerConfig *managerconfig.Store
	kube          *reconcilex.Kube
	now           func() time.Time
}

// NewReconciler constructs a namespace needy Reconciler with its Kube handle
// and clock initialized once.
func NewReconciler(c client.Client, scheme *runtime.Scheme, cfg Config, opts ...ReconcilerOption) *Reconciler {
	r := &Reconciler{
		Client: c,
		Scheme: scheme,
		Config: cfg,
		kube:   reconcilex.NewKube(c, reconcilex.WithScheme(scheme)),
		now:    time.Now,
	}

	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}

	return r
}

// namespaceDemand summarizes what a namespace needs from needy.
type namespaceDemand struct {
	// workspaces serve as executors.
	workspaces []workspacesv1alpha1.Workspace
	// live is true while an Actor needs the daemon.
	live bool
	// liveUntil is when the daemon may scale to zero, if no Actor is live
	// for another reason.
	liveUntil time.Time
}

func (d *namespaceDemand) ShouldExist() bool {
	return len(d.workspaces) > 0 || d.live
}

func (d *namespaceDemand) DesiredReplicas() int32 {
	if d.ShouldExist() {
		return 1
	}

	return 0
}

func (d *namespaceDemand) RequeueAt() time.Time {
	return d.liveUntil
}

// +kubebuilder:rbac:groups=apps,resources=deployments,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=services;persistentvolumeclaims;secrets,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=networking.k8s.io,resources=networkpolicies,verbs=get;list;watch;create;update;patch;delete

// Reconcile handles one namespace; the request name is always needypod.DaemonName.
func (r *Reconciler) Reconcile(ctx context.Context, request ctrl.Request) (ctrl.Result, error) {
	return reconcilex.ResultFromError(r.reconcile(ctx, request.Namespace))
}

// SetupWithManager sets up the controller with the Manager.
func (r *Reconciler) SetupWithManager(mgr ctrl.Manager) error {
	needyObjects := builder.WithPredicates(predicate.NewPredicateFuncs(func(object client.Object) bool {
		_, managed := object.GetLabels()[workspacesv1alpha1.NeedyComponentLabel]
		return managed
	}))

	return ctrl.NewControllerManagedBy(mgr).
		Named("workspaces-needy").
		Watches(&workspacesv1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(needyNamespaceRequest)).
		Watches(&workspacesv1alpha1.Actor{}, handler.EnqueueRequestsFromMapFunc(needyNamespaceRequest)).
		Watches(&appsv1.Deployment{}, handler.EnqueueRequestsFromMapFunc(needyNamespaceRequest), needyObjects).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(needyNamespaceRequest), builder.WithPredicates(predicate.NewPredicateFuncs(func(object client.Object) bool {
			return object.GetLabels()[workspacesv1alpha1.NeedyComponentLabel] == needypod.ComponentDaemon.String()
		}))).
		Complete(r)
}

func (r *Reconciler) config() Config {
	return needypod.ResolveConfig(r.managerConfig, r.Config)
}

func (r *Reconciler) reconcile(ctx context.Context, namespace string) error {
	cfg := r.config()
	if !cfg.IsEnabled() {
		return nil
	}

	demand, err := r.resolveNamespaceDemand(ctx, namespace)
	if err != nil {
		return err
	}

	var deployment appsv1.Deployment

	err = r.Get(ctx, types.NamespacedName{Namespace: namespace, Name: needypod.DaemonName}, &deployment)
	if err != nil {
		if !apierrors.IsNotFound(err) {
			return fmt.Errorf("get needy daemon Deployment %s/%s: %w", namespace, needypod.DaemonName, err)
		}

		if !demand.ShouldExist() {
			return nil
		}
	}

	runners := make([]needy.StaticRunner, 0, len(demand.workspaces))

	for i := range demand.workspaces {
		runner, err := r.ensureExecutorCredential(ctx, &demand.workspaces[i])
		if err != nil {
			return err
		}

		runners = append(runners, *runner)
	}

	controller, err := r.ensureControllerClient(ctx, namespace)
	if err != nil {
		return err
	}

	err = r.ensureFilesSecret(ctx, namespace, runners, []needy.StaticClient{*controller})
	if err != nil {
		return err
	}

	if cfg.DaemonStorageClass != "" {
		err := r.ensureStateClaim(ctx, namespace, cfg)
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
		err := r.ensureNetworkPolicies(ctx, namespace, cfg)
		if err != nil {
			return err
		}
	}

	if requeueAt := demand.RequeueAt(); !requeueAt.IsZero() {
		// Scale to zero once the last grace ends.
		return reconcilex.AwaitUntil(requeueAt.Add(time.Second), r.now())
	}

	return nil
}

// resolveNamespaceDemand returns the namespace's executor Workspaces and
// whether an Actor needs the daemon.
func (r *Reconciler) resolveNamespaceDemand(ctx context.Context, namespace string) (*namespaceDemand, error) {
	workspaces, err := r.executorWorkspaces(ctx, namespace)
	if err != nil {
		return nil, err
	}

	demand := &namespaceDemand{workspaces: workspaces}

	var actors workspacesv1alpha1.ActorList

	err = r.List(ctx, &actors, client.InNamespace(namespace))
	if err != nil {
		return nil, fmt.Errorf("list Actors in namespace %s: %w", namespace, err)
	}

	now := r.now()

	for i := range actors.Items {
		actor := &actors.Items[i]
		// A deleting Actor still needs the daemon to stop its run, and an
		// ended one to revoke its runner's credential.
		if !actor.Status.Phase.IsTerminal() || actor.DeletionTimestamp != nil ||
			workspaceobj.NeedsCredentialRevocation(actor) {
			demand.live = true
			continue
		}

		if actor.Status.CompletedAt == nil {
			continue
		}

		if until := actor.Status.CompletedAt.Add(needyDaemonGrace); until.After(now) {
			demand.live = true
			if until.After(demand.liveUntil) {
				demand.liveUntil = until
			}
		}
	}

	return demand, nil
}

// executorWorkspaces returns the namespace's executor Workspaces.
func (r *Reconciler) executorWorkspaces(ctx context.Context, namespace string) ([]workspacesv1alpha1.Workspace, error) {
	var workspaceList workspacesv1alpha1.WorkspaceList

	err := r.List(ctx, &workspaceList, client.InNamespace(namespace))
	if err != nil {
		return nil, fmt.Errorf("list Workspaces in namespace %s: %w", namespace, err)
	}

	var workspaces []workspacesv1alpha1.Workspace

	for _, workspace := range workspaceList.Items {
		if workspace.DeletionTimestamp == nil && workspace.Spec.Needy != nil && workspace.Spec.Needy.Executor != nil {
			workspaces = append(workspaces, workspace)
		}
	}

	return workspaces, nil
}

// ensureExecutorCredential keeps one credential per executor Workspace. The
// Workspace owns its Secret, and the daemon learns only its hash.
func (r *Reconciler) ensureExecutorCredential(ctx context.Context, workspace *workspacesv1alpha1.Workspace) (*needy.StaticRunner, error) {
	name := needypod.WorkspaceRunnerName(workspace.Name)
	secret := &corev1.Secret{
		Namespace: workspace.Namespace,
		Name:      needypod.ExecutorSecretName(workspace.Name),
	}

	_, err := r.kube.Ensure(ctx, secret, func() error {
		if secret.Labels == nil {
			secret.Labels = make(map[string]string)
		}

		secret.Labels[workspacesv1alpha1.NeedyComponentLabel] = needypod.ComponentExecutor.String()
		secret.Labels[workspacesv1alpha1.NeedyWorkspaceLabel] = workspace.Name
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
		return nil, fmt.Errorf("ensure needy executor credential of Workspace %s: %w", workspace.Name, err)
	}

	labels := map[string]string{workspacesv1alpha1.NeedyWorkspaceLabel: workspace.Name}
	maps.Copy(labels, workspace.Spec.Needy.Executor.Labels)

	return &needy.StaticRunner{
		Name:           name,
		CredentialHash: needy.Hash(string(secret.Data[needypod.CredentialKey])),
		Roles:          []needy.Role{needy.RoleExecutor},
		Labels:         labels,
	}, nil
}

// ensureControllerClient keeps the manager's static admin token in a
// Secret that only the manager reads, and returns its clients file entry.
func (r *Reconciler) ensureControllerClient(ctx context.Context, namespace string) (*needy.StaticClient, error) {
	secret := &corev1.Secret{
		Namespace: namespace,
		Name:      needypod.ClientSecretName,
	}

	_, err := r.kube.Ensure(ctx, secret, func() error {
		secret.Labels = map[string]string{workspacesv1alpha1.NeedyComponentLabel: needypod.ComponentClient.String()}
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
		return nil, fmt.Errorf("ensure needy client Secret %s/%s: %w", namespace, needypod.ClientSecretName, err)
	}

	return &needy.StaticClient{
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

	_, err = r.kube.Ensure(ctx, secret, func() error {
		secret.Labels = map[string]string{workspacesv1alpha1.NeedyComponentLabel: needypod.ComponentDaemon.String()}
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

func (r *Reconciler) ensureStateClaim(ctx context.Context, namespace string, cfg Config) error {
	claim := &corev1.PersistentVolumeClaim{
		Namespace: namespace,
		Name:      needypod.StateClaimName,
	}

	err := r.Get(ctx, client.ObjectKeyFromObject(claim), claim)
	if err == nil {
		return nil
	}

	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get needy daemon state claim %s/%s: %w", namespace, needypod.StateClaimName, err)
	}

	desired := needypod.StateClaim(namespace, cfg.DaemonStorageClass)

	err = r.Create(ctx, desired)
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			return nil
		}

		return fmt.Errorf("create needy daemon state claim %s/%s: %w", namespace, needypod.StateClaimName, err)
	}

	return nil
}

func (r *Reconciler) ensureDaemon(ctx context.Context, namespace string, cfg Config, replicas int32) error {
	deployment := &appsv1.Deployment{
		Namespace: namespace,
		Name:      needypod.DaemonName,
	}

	_, err := r.kube.Ensure(ctx, deployment, func() error {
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

	_, err := r.kube.Ensure(ctx, service, func() error {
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

func (r *Reconciler) ensureNetworkPolicies(ctx context.Context, namespace string, cfg Config) error {
	for _, desired := range needypod.NamespacePolicies(cfg, namespace) {
		policy := &networkingv1.NetworkPolicy{
			Namespace: namespace,
			Name:      desired.Name,
		}

		_, err := r.kube.Ensure(ctx, policy, func() error {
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

func needyNamespaceRequest(_ context.Context, object client.Object) []reconcile.Request {
	return []reconcile.Request{
		{
			Namespace: object.GetNamespace(),
			Name:      needypod.DaemonName,
		},
	}
}
