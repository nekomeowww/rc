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
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/nekomeowww/rc/pkg/needy/profile"
)

// BuiltinProfile is the profile text that extends a profile shipped with
// needy.
func BuiltinProfile(name string) string {
	return "extends: builtin:" + name + "\n"
}

// ExecutorBinding places one executor of a profile on either a needy runner
// (a Workspace) or an external RBEP endpoint (a per-Actor bridge Pod).
type ExecutorBinding struct {
	Runner   string
	Endpoint string
}

// ProfileOptions holds what rc injects into a profile when placing a run.
type ProfileOptions struct {
	ActorRunner string
	ActorEnv    map[string]string
	Executors   map[string]ExecutorBinding
}

// ComposeProfile places a profile: it sets the actor's runner, merges any
// resolved actor environment variables, and binds every executor to either a
// runner or an endpoint. It adds a native executor for a runner binding that
// the profile does not name. needy validates the rest when the run is created.
//
// A part without a runner or endpoint would run on the daemon's own Pod, next
// to its state, so the profile may not choose runners or endpoints itself, and
// every executor that it names must be bound. actor.network.services is
// refused too: its URLs bypass the gateway's egress policy and reach whatever
// the daemon can.
func ComposeProfile(text string, options ProfileOptions) (string, error) {
	decoded, err := profile.Decode([]byte(text))
	if err != nil {
		return "", fmt.Errorf("profile is not valid: %w", err)
	}

	if decoded.Actor == nil {
		decoded.Actor = &profile.Actor{}
	}

	if decoded.Actor.Runner != nil {
		return "", errors.New("profile sets actor.runner; rc chooses the actor runner")
	}

	if decoded.Actor.Network != nil && len(decoded.Actor.Network.Services) > 0 {
		return "", errors.New("profile sets actor.network.services, which bypasses the gateway's egress policy")
	}

	decoded.Actor.Runner = &profile.RunnerSelector{Name: options.ActorRunner}

	if len(options.ActorEnv) > 0 {
		if decoded.Actor.Env == nil {
			decoded.Actor.Env = make(map[string]string, len(options.ActorEnv))
		}

		maps.Copy(decoded.Actor.Env, options.ActorEnv)
	}

	for _, name := range slices.Sorted(maps.Keys(decoded.Executors)) {
		if decoded.Executors[name].Runner != nil {
			return "", fmt.Errorf("profile executor %s sets runner; rc chooses executor runners", name)
		}

		if decoded.Executors[name].Endpoint != nil {
			return "", fmt.Errorf("profile executor %s sets endpoint; rc chooses executor endpoints", name)
		}

		if _, bound := options.Executors[name]; !bound {
			return "", fmt.Errorf("profile executor %s is not bound to a Workspace or endpoint", name)
		}
	}

	if decoded.Executors == nil && len(options.Executors) > 0 {
		decoded.Executors = make(map[string]profile.Executor, len(options.Executors))
	}

	for name, binding := range options.Executors {
		executor, named := decoded.Executors[name]

		switch {
		case binding.Endpoint != "":
			endpoint := binding.Endpoint
			executor.Endpoint = &endpoint
			executor.Runner = nil
		case binding.Runner != "":
			if !named {
				native := profile.ExecutorDriverNative
				executor.Driver = &native
			}

			executor.Runner = &profile.RunnerSelector{Name: binding.Runner}
		default:
			return "", fmt.Errorf("executor binding %s has neither runner nor endpoint", name)
		}

		decoded.Executors[name] = executor
	}

	data, err := decoded.Encode()
	if err != nil {
		return "", fmt.Errorf("render profile: %w", err)
	}

	return string(data), nil
}
