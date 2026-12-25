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

package actorctrl

import (
	"context"
	"errors"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/needy"
)

var errDaemonNotReady = errors.New("the namespace's needy daemon is not ready")

// pass is the state the phases of one Actor pass share. NewState reads, from
// the cache, every child that more than one phase looks at.
type pass struct {
	*reconcilex.Pass[*workspacesv1alpha1.Actor]

	cfg     needyobj.Config
	daemons *daemonConns

	deployment   *appsv1.Deployment
	clientSecret *corev1.Secret
	// workspaces holds the executor Workspaces by name; a missing one is nil.
	workspaces map[string]*workspacesv1alpha1.Workspace
	// bridgePods holds the bridge Pods by executor binding name.
	bridgePods map[string]*corev1.Pod
	runnerPod  *corev1.Pod
	credential *corev1.Secret

	// executorsReady is what ExecutorsReady observed before it acted.
	executorsReady bool
	// executors are the resolved executor bindings, set once every executor
	// is ready.
	executors map[string]needy.ExecutorBinding
	// executorFailure says why an executor of a started run failed.
	executorFailure string
	// profileName and baseProfile are the profile source, read by
	// RunnerReady for RunCreated.
	profileName string
	baseProfile string
	// abort is the first permanent failure found in this pass. Running ends
	// the Actor with it.
	abort *failure
}

type failure struct {
	reason  string
	message string
}

func (r *Reconciler) newPass(p *reconcilex.Pass[*workspacesv1alpha1.Actor]) (*pass, error) {
	actor := p.Object()
	state := &pass{
		Pass:       p,
		cfg:        r.config(),
		daemons:    daemonConnsFrom(p, r.dialer),
		workspaces: make(map[string]*workspacesv1alpha1.Workspace, len(actor.Spec.Executors)),
		bridgePods: make(map[string]*corev1.Pod, len(actor.Spec.Executors)),
	}

	var err error

	state.deployment, err = state.Get[appsv1.Deployment](state.key(needyobj.DaemonName))
	if err != nil {
		return nil, err
	}

	state.clientSecret, err = state.Get[corev1.Secret](state.key(needyobj.ClientSecretName))
	if err != nil {
		return nil, err
	}

	for _, binding := range actor.Spec.Executors {
		if binding.WorkspaceRef != nil {
			state.workspaces[binding.WorkspaceRef.Name], err = state.Get[workspacesv1alpha1.Workspace](state.key(binding.WorkspaceRef.Name))
			if err != nil {
				return nil, err
			}
		}

		if binding.Endpoint != nil {
			state.bridgePods[binding.Name], err = state.Get[corev1.Pod](state.key(needyobj.ActorBridgePodName(actor, binding.Name)))
			if err != nil {
				return nil, err
			}
		}
	}

	state.runnerPod, err = state.Get[corev1.Pod](state.key(needyobj.ActorPodName(actor)))
	if err != nil {
		return nil, err
	}

	state.credential, err = state.Get[corev1.Secret](state.key(needyobj.ActorCredentialSecretName(actor)))
	if err != nil {
		return nil, err
	}

	return state, nil
}

func (s *pass) key(name string) client.ObjectKey {
	return client.ObjectKey{Namespace: s.Object().Namespace, Name: name}
}

func (s *pass) started() bool {
	return s.Object().Status.RunID != ""
}

func (s *pass) ended() bool {
	return s.Object().Status.Phase.IsTerminal()
}

// preparing reports whether the start phases still have work to do.
func (s *pass) preparing() bool {
	return !s.ended() && !s.started() && s.abort == nil
}

// fail records a permanent failure for Running to end the Actor with, and
// reports it as the observation of the phase that found it.
func (s *pass) fail(reason, format string, args ...any) reconcilex.Observation {
	message := fmt.Sprintf(format, args...)
	if s.abort == nil {
		s.abort = &failure{
			reason:  reason,
			message: message,
		}
	}

	return reconcilex.Unhealthy(reason, "%s", message)
}

// recorded returns the observation an ended Actor recorded for condType. An
// ended Actor's start conditions no longer change, so a recorded Unknown is
// reported as Unhealthy: nothing will resolve it.
func (s *pass) recorded(condType string) reconcilex.Observation {
	observation, ok := reconcilex.NewObservationFromCondition(meta.FindStatusCondition(s.Object().Status.Conditions, condType), reconcilex.TrueIsHealthy)

	switch {
	case !ok:
		return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonEnded, "The Actor has ended")
	case observation.IsHealthy():
		return observation
	default:
		return reconcilex.Unhealthy(observation.Reason(), "%s", observation.Message())
	}
}

// daemon returns the namespace's daemon, dialed at most once per pass.
func (s *pass) daemon() (*needy.Client, error) {
	if !isDaemonAvailable(s.deployment, s.clientSecret) {
		return nil, errDaemonNotReady
	}

	return s.daemons.dial(s, s.Object().Namespace, string(s.clientSecret.Data[needyobj.ClientTokenKey]))
}

// daemonError turns ErrUnauthenticated from a daemon call into a wait.
func (s *pass) daemonError(err error) (reconcilex.Observation, error) {
	if errors.Is(err, needy.ErrUnauthenticated) {
		// NOTICE: the daemon reloads the manager's client token from its
		// clients file, which rc cannot watch. Retry at daemonPoll.
		s.RequeueAt(s.Now().Add(daemonPoll))

		return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonWaitingForDaemon, "Waiting for the needy daemon to load the manager's token"), nil
	}

	return reconcilex.Observation{}, err
}

// blocked reports, for the start phase that owns own and whose need is not
// healthy, the need's own reason, so Ready names the first cause and not the
// chain of waits. An ended Actor keeps what it recorded.
func (s *pass) blocked(own string, need metav1.Condition) reconcilex.Observation {
	if s.ended() {
		return s.recorded(own)
	}

	if need.Reason == "" {
		return reconcilex.Observation{}
	}

	return reconcilex.Unhealthy(need.Reason, "%s", need.Message)
}

func isDaemonAvailable(deployment *appsv1.Deployment, clientSecret *corev1.Secret) bool {
	return deployment != nil &&
		deployment.Status.AvailableReplicas > 0 &&
		clientSecret != nil &&
		len(clientSecret.Data[needyobj.ClientTokenKey]) > 0
}

type daemonConnsKey struct{}

// daemonConns holds the daemon connections of one Reconcile call, so a pass
// dials each daemon once and closes it when the call returns.
type daemonConns struct {
	dialer needy.Dialer
	conns  map[string]*needy.Client
}

func withDaemonConns(ctx context.Context, dialer needy.Dialer) (context.Context, func()) {
	conns := &daemonConns{
		dialer: dialer,
		conns:  make(map[string]*needy.Client),
	}

	return context.WithValue(ctx, daemonConnsKey{}, conns), conns.close
}

// daemonConnsFrom returns the connections of ctx, or a fresh set when ctx
// has none (Finalize and tests that call the inner Reconciler).
func daemonConnsFrom(ctx context.Context, dialer needy.Dialer) *daemonConns {
	if conns, ok := ctx.Value(daemonConnsKey{}).(*daemonConns); ok {
		return conns
	}

	return &daemonConns{
		dialer: dialer,
		conns:  make(map[string]*needy.Client),
	}
}

func (c *daemonConns) dial(ctx context.Context, namespace, token string) (*needy.Client, error) {
	if conn, ok := c.conns[namespace]; ok {
		return conn, nil
	}

	raw, err := c.dialer.Dial(ctx, needyobj.DaemonAddress(namespace), token)
	if err != nil {
		return nil, fmt.Errorf("dial needy daemon: %w", err)
	}

	conn := needy.NewClient(raw)
	c.conns[namespace] = conn

	return conn, nil
}

func (c *daemonConns) close() {
	for _, conn := range c.conns {
		_ = conn.Close()
	}

	clear(c.conns)
}
