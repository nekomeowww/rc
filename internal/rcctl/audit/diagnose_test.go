package audit

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMissingCoverageNeverMeansMissingResource(t *testing.T) {
	t.Parallel()

	ref := Reference{Target: ObjectRef{APIVersion: "v1", Kind: podKind, Namespace: testNamespace, Name: "runtime"}, Relation: runtimeRelation}
	inventory := Inventory{Namespace: testNamespace, Complete: true}
	assert.Equal(t, "RuntimeUnknown", unresolvedDependency(Resource{}, ref, inventory).Code)
	inventory.Coverage = []Observation{{APIVersion: "v1", Kind: podKind, Complete: true}}
	inventory.Namespace = "another"
	assert.Equal(t, "RuntimeUnknown", unresolvedDependency(Resource{}, ref, inventory).Code)
}
