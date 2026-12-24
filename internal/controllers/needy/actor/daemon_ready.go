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
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	needyobj "github.com/nekomeowww/rc/internal/objects/workspaces/needy"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// observeDaemon reports whether the manager can run Actors and the
// namespace's daemon is available with the manager's client token. The
// namespace controller creates both; the Deployment watch wakes the Actor.
func (s *pass) observeDaemon() (reconcilex.Observation, error) {
	if reason := s.cfg.ActorUnavailableReason(); reason != "" {
		if needyobj.ActorNeedsDaemon(s.Object()) {
			// NOTICE: the manager configuration store is not a watch source
			// of this controller, so a configuration that enables needy is
			// read again at configPoll.
			s.RequeueAt(s.Now().Add(configPoll))
		}

		return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonNeedyNotConfigured, "%s", reason), nil
	}

	if !isDaemonAvailable(s.deployment, s.clientSecret) {
		return reconcilex.Unhealthy(workspacesv1alpha1.ActorReasonWaitingForDaemon, "Waiting for the namespace's needy daemon"), nil
	}

	return reconcilex.Healthy(workspacesv1alpha1.ActorReasonDaemonAvailable, "The namespace's needy daemon is available"), nil
}
