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

package managerconfig

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"cel.dev/cel-go/cel"
)

const rolloutCELCostLimit = 1000

var rolloutCELEnv = sync.OnceValues(func() (*cel.Env, error) {
	return cel.NewEnv(
		cel.Variable("workspace", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("env", cel.MapType(cel.StringType, cel.DynType)),
		cel.Variable("name", cel.StringType),
		cel.Variable("uid", cel.StringType),
		cel.Variable("runtimeClass", cel.StringType),
		cel.Variable("labels", cel.MapType(cel.StringType, cel.StringType)),
		cel.Variable("annotations", cel.MapType(cel.StringType, cel.StringType)),
		cel.Variable("hasGPU", cel.BoolType),
		cel.Variable("hasResourceClaims", cel.BoolType),
	)
})

type cachedCELProgram struct {
	prog cel.Program
	err  error
}

var compiledWhenCache sync.Map // map[string]cachedCELProgram

func compileWhenExpression(expr string) (cel.Program, error) {
	trimmed := strings.TrimSpace(expr)
	if trimmed == "" {
		return nil, nil
	}

	if cached, ok := compiledWhenCache.Load(trimmed); ok {
		entry, _ := cached.(cachedCELProgram)
		return entry.prog, entry.err
	}

	env, err := rolloutCELEnv()
	if err != nil {
		return nil, fmt.Errorf("initialize CEL environment: %w", err)
	}

	ast, issues := env.Compile(trimmed)
	if issues != nil && issues.Err() != nil {
		compileErr := fmt.Errorf("compile CEL expression: %w", issues.Err())
		compiledWhenCache.Store(trimmed, cachedCELProgram{err: compileErr})

		return nil, compileErr
	}

	if ast.OutputType() != cel.BoolType {
		typeErr := fmt.Errorf("CEL expression must return bool, got %s", ast.OutputType().String())
		compiledWhenCache.Store(trimmed, cachedCELProgram{err: typeErr})

		return nil, typeErr
	}

	prog, err := env.Program(ast, cel.CostLimit(rolloutCELCostLimit))
	if err != nil {
		progErr := fmt.Errorf("build CEL program: %w", err)
		compiledWhenCache.Store(trimmed, cachedCELProgram{err: progErr})

		return nil, progErr
	}

	compiledWhenCache.Store(trimmed, cachedCELProgram{prog: prog})

	return prog, nil
}

func evalWhenExpression(prog cel.Program, expr string, ctx EvalContext) bool {
	if prog == nil {
		if strings.TrimSpace(expr) == "" {
			return true
		}

		compiled, err := compileWhenExpression(expr)
		if err != nil {
			return false
		}

		prog = compiled
	}

	labels := ctx.Labels
	if labels == nil {
		labels = map[string]string{}
	}

	annotations := ctx.Annotations
	if annotations == nil {
		annotations = map[string]string{}
	}

	target := map[string]any{
		"namespace":         ctx.Namespace,
		"name":              ctx.Name,
		"uid":               ctx.UID,
		"runtimeClass":      ctx.RuntimeClass,
		"labels":            labels,
		"annotations":       annotations,
		"hasGPU":            ctx.HasGPU,
		"hasResourceClaims": ctx.HasResourceClaims,
	}

	out, _, err := prog.Eval(map[string]any{
		"workspace":         target,
		"env":               target,
		"name":              ctx.Name,
		"uid":               ctx.UID,
		"runtimeClass":      ctx.RuntimeClass,
		"labels":            labels,
		"annotations":       annotations,
		"hasGPU":            ctx.HasGPU,
		"hasResourceClaims": ctx.HasResourceClaims,
	})
	if err != nil {
		return false
	}

	matched, ok := out.Value().(bool)
	if !ok {
		return false
	}

	return matched
}

// compileRolloutRules pre-compiles CEL "when" expressions across all rules in
// a RolloutSpec so Evaluate executes without recompiling per reconcile.
func compileRolloutRules[T any](spec *RolloutSpec[T]) error {
	if spec == nil {
		return nil
	}

	for i := range spec.Rules {
		err := compileRuleMatcher(&spec.Rules[i].RuleMatcher)
		if err != nil {
			return err
		}
	}

	return nil
}

// compile pre-compiles every CEL "when" expression in RolloutsConfig.
func (c *RolloutsConfig) compile() error {
	if c == nil {
		return nil
	}

	err := errors.Join(
		compileRolloutRules(c.HomeVolumeMode),
		compileRolloutRules(c.RunnerImage),
		compileRolloutRules(c.RCKubeImage),
		compileRolloutRules(c.LXCFSDir),
		compileRolloutRules(c.DockerDinDImage),
		compileRolloutRules(c.DockerStorageVolumeMode),
		compileRolloutRules(c.ArchiveKopiaImage),
		compileRolloutRules(c.ArchiveRestoreParallel),
		compileRolloutRules(c.ArchiveRestoreMode),
		compileRolloutRules(c.ArchiveFormat),
		compileRolloutRules(c.ArchiveAfterSuspended),
	)
	if err != nil {
		return err
	}

	for name, spec := range c.Features {
		err := compileRolloutRules(&spec)
		if err != nil {
			return fmt.Errorf("features.%s: %w", name, err)
		}

		c.Features[name] = spec
	}

	return nil
}
