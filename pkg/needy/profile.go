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

type profileConfig struct {
	actorRunner string
	actorEnv    map[string]string
	executors   map[string]ExecutorBinding
}

// ProfileOption configures what rc injects into a profile when placing a run.
type ProfileOption func(*profileConfig)

// WithActorRunner sets the runner name placed on actor.runner.
func WithActorRunner(name string) ProfileOption {
	return func(cfg *profileConfig) {
		cfg.actorRunner = name
	}
}

// WithActorEnv merges resolved actor environment variables into actor.env.
func WithActorEnv(env map[string]string) ProfileOption {
	return func(cfg *profileConfig) {
		cfg.actorEnv = env
	}
}

// WithExecutors binds named profile executors to runners or endpoints.
func WithExecutors(executors map[string]ExecutorBinding) ProfileOption {
	return func(cfg *profileConfig) {
		cfg.executors = executors
	}
}

func applyProfileOptions(opts []ProfileOption) profileConfig {
	var cfg profileConfig

	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return cfg
}

// NewProfileFromString places a profile: it sets the actor's runner, merges any
// resolved actor environment variables, and binds every executor to either a
// runner or an endpoint. It adds a native executor for a runner binding that
// the profile does not name. needy validates the rest when the run is created.
//
// A part without a runner or endpoint would run on the daemon's own Pod, next
// to its state, so the profile may not choose runners or endpoints itself, and
// every executor that it names must be bound. actor.network.services is
// refused too: its URLs bypass the gateway's egress policy and reach whatever
// the daemon can.
func NewProfileFromString(baseYAML string, opts ...ProfileOption) (string, error) {
	cfg := applyProfileOptions(opts)

	decoded, err := preparePlacementProfile(baseYAML, cfg)
	if err != nil {
		return "", err
	}

	mergeActorEnv(decoded, cfg.actorEnv)

	data, err := decoded.Encode()
	if err != nil {
		return "", fmt.Errorf("render profile: %w", err)
	}

	return string(data), nil
}

func preparePlacementProfile(text string, cfg profileConfig) (*profile.Profile, error) {
	decoded, err := profile.Decode([]byte(text))
	if err != nil {
		return nil, fmt.Errorf("profile is not valid: %w", err)
	}

	if decoded.Actor == nil {
		decoded.Actor = &profile.Actor{}
	}

	if decoded.Actor.Runner != nil {
		return nil, errors.New("profile sets actor.runner; rc chooses the actor runner")
	}

	if decoded.Actor.Network != nil && len(decoded.Actor.Network.Services) > 0 {
		return nil, errors.New("profile sets actor.network.services, which bypasses the gateway's egress policy")
	}

	decoded.Actor.Runner = &profile.RunnerSelector{Name: cfg.actorRunner}

	for _, name := range slices.Sorted(maps.Keys(decoded.Executors)) {
		if decoded.Executors[name].Runner != nil {
			return nil, errors.New("profile executor " + name + " sets runner; rc chooses executor runners")
		}

		if decoded.Executors[name].Endpoint != nil {
			return nil, errors.New("profile executor " + name + " sets endpoint; rc chooses executor endpoints")
		}

		if _, bound := cfg.executors[name]; !bound {
			return nil, errors.New("profile executor " + name + " is not bound to a Workspace or endpoint")
		}
	}

	if decoded.Executors == nil && len(cfg.executors) > 0 {
		decoded.Executors = make(map[string]profile.Executor, len(cfg.executors))
	}

	for _, name := range slices.Sorted(maps.Keys(cfg.executors)) {
		binding := cfg.executors[name]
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
			return nil, errors.New("executor binding " + name + " has neither runner nor endpoint")
		}

		decoded.Executors[name] = executor
	}

	return decoded, nil
}

func mergeActorEnv(decoded *profile.Profile, actorEnv map[string]string) {
	if len(actorEnv) == 0 {
		return
	}

	if decoded.Actor.Env == nil {
		decoded.Actor.Env = make(map[string]string, len(actorEnv))
	}

	maps.Copy(decoded.Actor.Env, actorEnv)
}

// LaunchProfiles holds the two rendered profiles needed to validate and launch
// a run: RunYAML carries resolved actor environment variables (which may
// include secrets), while PlacementYAML strips ActorEnv so CheckPlacement
// never sends secret values over the check RPC.
type LaunchProfiles struct {
	RunYAML       string
	PlacementYAML string
}

// NewLaunchProfilesFromString composes both the full run profile (with
// ActorEnv) and the secret-free placement profile (without ActorEnv). ActorEnv
// is stripped from PlacementYAML so CheckPlacement validates placement without
// exposing resolved environment secrets.
func NewLaunchProfilesFromString(baseYAML string, opts ...ProfileOption) (*LaunchProfiles, error) {
	cfg := applyProfileOptions(opts)

	decoded, err := preparePlacementProfile(baseYAML, cfg)
	if err != nil {
		return nil, err
	}

	placementBytes, err := decoded.Encode()
	if err != nil {
		return nil, fmt.Errorf("render placement profile: %w", err)
	}

	placementYAML := string(placementBytes)
	runYAML := placementYAML

	if len(cfg.actorEnv) > 0 {
		mergeActorEnv(decoded, cfg.actorEnv)

		runBytes, err := decoded.Encode()
		if err != nil {
			return nil, fmt.Errorf("render run profile: %w", err)
		}

		runYAML = string(runBytes)
	}

	return &LaunchProfiles{
		RunYAML:       runYAML,
		PlacementYAML: placementYAML,
	}, nil
}
