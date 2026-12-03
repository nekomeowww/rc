package builder

import (
	"fmt"
	"maps"
	"slices"

	"al.essio.dev/pkg/shellescape"

	"github.com/nekomeowww/rc/enva/pkg/builder/step"
	"github.com/nekomeowww/rc/enva/pkg/builder/syspkg"
	"github.com/nekomeowww/rc/enva/pkg/devcontainer"
	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/enva/pkg/feature"
)

const (
	// Version identifies how EnvSpecs are built, for buildKey hashing:
	// setup steps run in place and are captured as one layer.
	Version = "enva/inplace-v1"
	// BuildKeyTagPrefix is the OCI tag prefix used for buildKey-addressed artifacts.
	BuildKeyTagPrefix = "bk-"
)

// SystemPlan is the ordered list of steps of the system section of an
// EnvSpec and the environment variables the resulting image declares.
type SystemPlan struct {
	Steps    []step.Step
	ImageEnv map[string]string
}

// NewSystemPlan turns the system section of spec into ordered shell steps:
// packages first, then features and run layers in their declared order.
// Overlays are built separately, see buildOverlays. Features must be
// fetched, sorted as feature.Fetch returns them. secrets maps secret IDs
// referenced by secret env values to their content.
func NewSystemPlan(spec *envspec.EnvSpec, features []feature.Prepared, secrets map[string][]byte) (*SystemPlan, error) {
	plan := &SystemPlan{
		ImageEnv: map[string]string{},
	}
	if spec.System == nil {
		return plan, nil
	}

	if len(spec.System.Packages) > 0 {
		s, err := syspkg.ComposeInstallStep(spec.System.PackageManager, spec.System.Packages)
		if err != nil {
			return nil, fmt.Errorf("system.packages: %w", err)
		}
		plan.Steps = append(plan.Steps, s)
	}

	// Features install in dependency order (as feature.Fetch sorted them)
	// at the feature slots of the layer list, while each keeps the env of
	// the layer that declared it.
	featureLayerEnv := map[string]map[string]envspec.EnvValue{}
	for _, layer := range spec.System.Layers {
		if layer.Kind() == envspec.SystemLayerKindFeature {
			featureLayerEnv[layer.Feature.Ref] = layer.Env
		}
	}
	featureCursor := 0
	for i, layer := range spec.System.Layers {
		layerVars := layer.Env
		var pf feature.Prepared
		if layer.Kind() == envspec.SystemLayerKindFeature {
			if featureCursor >= len(features) {
				return nil, fmt.Errorf("system.layers[%d]: feature %q was not fetched", i, layer.Feature.Ref)
			}
			pf = features[featureCursor]
			featureCursor++
			layerVars = featureLayerEnv[pf.Ref]
		}
		layerEnv, err := resolveStepEnv(mergeEnvMaps(spec.System.Env, layerVars), secrets)
		if err != nil {
			return nil, fmt.Errorf("system.layers[%d]: %w", i, err)
		}
		env := maps.Clone(plan.ImageEnv)
		maps.Copy(env, layerEnv)

		var s step.Step
		switch layer.Kind() {
		case envspec.SystemLayerKindFeature:
			s = featureInstallStep(pf, devcontainer.DefaultInstallUsers)
			// Later steps and the image see the feature's containerEnv, as
			// with ENV in a Dockerfile.
			maps.Copy(plan.ImageEnv, pf.Metadata.ContainerEnv)
		case envspec.SystemLayerKindRun:
			s = runLayerStep(layer, i)
		default:
			return nil, fmt.Errorf("system.layers[%d]: names neither a feature nor a run script", i)
		}
		maps.Copy(env, s.Env)
		s.Env = env
		plan.Steps = append(plan.Steps, s)
	}

	return plan, nil
}

// featureInstallStep returns the step that runs the install.sh of pf from
// pf.Dir, where the fetched Feature is unpacked, with users and the
// Feature's options (see devcontainer.Feature.OptionEnv) in its environment.
// The step makes install.sh executable and invokes it directly, as the
// specification requires.
// Source: https://github.com/devcontainers/spec/blob/301f5b59537f/docs/specs/devcontainer-features.md#L250-L254
func featureInstallStep(pf feature.Prepared, users devcontainer.InstallUsers) step.Step {
	env := users.Env()
	maps.Copy(env, pf.OptionEnv())

	return step.Step{
		Name:   "install-feature-" + pf.ID(),
		Script: fmt.Sprintf("cd %s && chmod +x ./install.sh && ./install.sh", shellescape.Quote(pf.Dir)),
		Env:    env,
	}
}

// runLayerStep returns the step of a run layer at index in its system
// section: named by the layer, or system-run-<index> without a name,
// running its script. The caller adds the environment the step runs with.
func runLayerStep(layer envspec.SystemLayer, index int) step.Step {
	name := layer.Name
	if name == "" {
		name = fmt.Sprintf("system-run-%d", index)
	}

	return step.Step{
		Name:   name,
		Script: layer.Run,
	}
}

// resolveStepEnv resolves literal values and reads secret values by ID.
func resolveStepEnv(env map[string]envspec.EnvValue, secrets map[string][]byte) (map[string]string, error) {
	out := make(map[string]string, len(env))
	for _, k := range slices.Sorted(maps.Keys(env)) {
		v := env[k]
		switch v.Type {
		case envspec.EnvValueTypeSecret:
			value, ok := secrets[v.Value]
			if !ok {
				return nil, fmt.Errorf("missing required build secret %q for %s", v.Value, k)
			}
			out[k] = string(value)
		default:
			out[k] = v.Value
		}
	}

	return out, nil
}

func mergeEnvMaps(
	base map[string]envspec.EnvValue,
	override map[string]envspec.EnvValue,
) map[string]envspec.EnvValue {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}
	out := make(map[string]envspec.EnvValue, len(base)+len(override))
	maps.Copy(out, base)
	maps.Copy(out, override)
	return out
}
