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

package devicectrl

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/exp/collection/set"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicev1alpha1 "github.com/nekomeowww/rc/apis/sdk/go/datad/device/v1alpha1"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/pkg/k8s/conditions"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// pass is the state the phases of one Device pass share. Fields are filled
// in table order: a phase reads only what an earlier phase set.
type pass struct {
	*reconcilex.Pass[*devicesv1alpha1.Device]

	conn *lifecycleConn

	// pod is the Device's running Pod: controlled by the Device, not
	// terminating, not terminal. nil when there is none.
	pod *corev1.Pod
	// oldPod is a Pod the Device controls that is terminating or terminal.
	oldPod *corev1.Pod
	// claimInFlight names a warm Pod that status.runtimePodName records but
	// the cache still shows as the pool's: the claim was written and the
	// cache has not caught up.
	claimInFlight string
	// claimedWarmPod is true in the pass that claimed pod from a warm pool.
	claimedWarmPod bool

	definition *devicesv1alpha1.DeviceDefinition // runtime_device_definition.go
	plan       *deviceobj.RuntimePlan            // runtime_definition.go
	rejection  *deviceobj.Rejection              // runtime_definition.go
	// deletedDefinition names the recorded RuntimeDefinition that was
	// deleted while the Device had no Pod (runtime_definition.go).
	deletedDefinition string

	pvc           *corev1.PersistentVolumeClaim // storage_state.go
	accessToken   string                        // access_tokens.go
	internalToken string                        // access_tokens.go
	// service is the Device Service as this pass read it (endpoint_service.go);
	// serviceRead tells a missing Service from one not read yet.
	service     *corev1.Service
	serviceRead bool
	// runtimeObserved is what RuntimePhase.Observe reported (runtime_pod.go).
	runtimeObserved reconcilex.Observation
	// guest is the last guest status the lifecycle service reported in this
	// pass (runtime_pod.go), nil when the pass did not ask.
	guest *devicev1alpha1.GetStatusResponse
}

func (r *DeviceReconciler) newPass(p *reconcilex.Pass[*devicesv1alpha1.Device]) (*pass, error) {
	conn, _ := p.Value(lifecycleConnKey{}).(*lifecycleConn)
	if conn == nil {
		conn = new(lifecycleConn)
	}

	s := &pass{
		Pass: p,
		conn: conn,
	}

	err := s.findPods()
	if err != nil {
		return nil, err
	}

	return s, nil
}

// findPods reads the Device's Pods from the cache: first by the names the
// Device knows (the recorded Pod, then the cold Pod), which also reads this
// controller's own recent creates and deletes, and then by label for a
// claimed warm Pod whose name a crash kept out of status.
func (s *pass) findPods() error {
	dev := s.Object()

	seen := make(set.Set[string], 2)
	for _, name := range []string{dev.Status.RuntimePodName, deviceobj.DevicePodName(dev.Name)} {
		if name == "" || seen.Contains(name) {
			continue
		}

		seen.Insert(name)

		pod, err := s.Get[corev1.Pod](client.ObjectKey{Namespace: dev.Namespace, Name: name})
		if err != nil {
			return fmt.Errorf("get Device Pod %s: %w", name, err)
		}

		if pod == nil {
			continue
		}

		if !metav1.IsControlledBy(pod, dev) {
			if name == dev.Status.RuntimePodName && deviceobj.HasWarmPoolProvenance(pod) {
				s.claimInFlight = name
			}

			continue
		}

		s.classify(pod)
	}

	if s.pod != nil {
		return nil
	}

	pods, err := s.List[corev1.PodList](
		client.InNamespace(dev.Namespace),
		client.MatchingLabels{deviceobj.LabelDeviceName: dev.Name},
	)
	if err != nil {
		return fmt.Errorf("list Device Pods: %w", err)
	}

	for i := range pods.Items {
		pod := &pods.Items[i]
		if !seen.Contains(pod.Name) && metav1.IsControlledBy(pod, dev) {
			s.classify(pod)
		}
	}

	return nil
}

func (s *pass) classify(pod *corev1.Pod) {
	active := pod.DeletionTimestamp.IsZero() && !conditions.IsPodTerminal(pod)

	switch {
	case active && s.pod == nil:
		s.pod = pod
		s.claimInFlight = ""
	case !active && s.oldPod == nil:
		s.oldPod = pod
	}
}

// podToken returns the internal token the guest of pod accepts: a claimed
// warm Pod mounts its pool's token Secret, a cold Pod the Device's own.
func (s *pass) podToken(pod *corev1.Pod) (string, error) {
	dev := s.Object()

	name := deviceobj.PodInternalTokenSecretName(pod, dev.Name)
	if name == deviceobj.DeviceInternalTokenSecretName(dev.Name) && s.internalToken != "" {
		return s.internalToken, nil
	}

	sec, err := s.Get[corev1.Secret](client.ObjectKey{Namespace: dev.Namespace, Name: name})
	if err != nil {
		return "", fmt.Errorf("read internal token Secret %s: %w", name, err)
	}

	if sec == nil {
		return "", errors.New("read internal token Secret " + name + ": not found")
	}

	return strings.TrimSpace(string(sec.Data[deviceobj.InternalTokenSecretKey])), nil
}

// lifecycle returns the lifecycle client of pod, opening it with open once
// per pass.
func (s *pass) lifecycle(pod *corev1.Pod, open lifecycleOpener) (LifecycleClient, error) {
	if s.conn.client != nil {
		return s.conn.client, nil
	}

	token, err := s.podToken(pod)
	if err != nil {
		return nil, err
	}

	lc, err := open(pod.Status.PodIP, token)
	if err != nil {
		return nil, fmt.Errorf("connect to Device lifecycle service of Pod %s: %w", pod.Name, err)
	}

	s.conn.client = lc

	return lc, nil
}

// lifecycleOpener opens the lifecycle client of a Device Pod.
type lifecycleOpener = func(podIP, token string) (LifecycleClient, error)

type lifecycleConnKey struct{}

// lifecycleConn holds the lifecycle connection of one pass. Reconcile closes
// it when the pass ends, so a pass that makes no RPC opens no connection.
type lifecycleConn struct {
	client LifecycleClient
}

func (c *lifecycleConn) close(ctx context.Context) {
	if c.client == nil {
		return
	}

	err := c.client.Close()
	if err != nil {
		log.FromContext(ctx).Error(err, "Could not close Device lifecycle connection")
	}
}
