package command

import (
	"testing"

	"github.com/stretchr/testify/assert"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

func fieldValues(fields []clioutput.Field) map[string]any {
	values := make(map[string]any, len(fields))
	for _, field := range fields {
		values[field.Name] = field.Value
	}

	return values
}

func TestResolvedRuntimeFields(t *testing.T) {
	t.Parallel()

	t.Run("shows the applied definition, short fingerprint, features, gates, and skipped definitions", func(t *testing.T) {
		t.Parallel()

		values := fieldValues(ResolvedRuntimeFields(&runtimedef.ResolvedRuntime{
			Definition:   &runtimedef.AppliedDefinition{Name: "sysbox", Generation: 3},
			Fingerprint:  "0123456789abcdef0123456789abcdef",
			Features:     []runtimedef.EnabledFeature{{Name: runtimedef.FeatureDocker, Mode: "Unprivileged"}, {Name: runtimedef.FeatureGPU}},
			FeatureGates: []string{"docker.allowUnsafeDefaultRuntime"},
			Skipped:      []runtimedef.SkippedDefinition{{Name: "broken", Reason: "spec.match.when: syntax error"}, {Name: "new", Reason: "not validated"}},
		}, &metav1.Condition{Status: metav1.ConditionTrue, Reason: "Resolved"}, &metav1.Condition{Status: metav1.ConditionFalse, Reason: "UpToDate"}))

		assert.Equal(t, "True (Resolved)", values["Runtime resolved"])
		assert.Equal(t, "sysbox (generation 3)", values["Runtime definition"])
		assert.Equal(t, "0123456789ab", values["Runtime fingerprint"])
		assert.Equal(t, "docker=Unprivileged, gpu", values["Runtime features"])
		assert.Equal(t, "docker.allowUnsafeDefaultRuntime", values["Runtime feature gates"])
		assert.Equal(t, "broken: spec.match.when: syntax error\nnew: not validated", values["Skipped runtime definitions"])
		assert.Equal(t, "False (UpToDate)", values["Outdated"])
	})

	t.Run("names the built-in preset when no definition applied", func(t *testing.T) {
		t.Parallel()

		values := fieldValues(ResolvedRuntimeFields(&runtimedef.ResolvedRuntime{Fingerprint: "abc"}, nil, nil))

		assert.Equal(t, "built-in preset", values["Runtime definition"])
		assert.Equal(t, "abc", values["Runtime fingerprint"])
		assert.Equal(t, "-", values["Runtime resolved"])
	})

	t.Run("shows dashes before the controller records a runtime", func(t *testing.T) {
		t.Parallel()

		values := fieldValues(ResolvedRuntimeFields(nil, &metav1.Condition{
			Status:  metav1.ConditionFalse,
			Reason:  "RuntimeDefinitionTie",
			Message: `RuntimeDefinitions "a", "b" select this workload at the same priority 10`,
		}, nil))

		assert.Equal(t, "-", values["Runtime definition"])
		assert.Equal(t, "-", values["Runtime fingerprint"])
		assert.Equal(t, `False (RuntimeDefinitionTie): RuntimeDefinitions "a", "b" select this workload at the same priority 10`, values["Runtime resolved"])
	})
}
