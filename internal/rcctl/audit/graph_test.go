package audit

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

func TestDoctorAttributesRepositoryHolders(t *testing.T) {
	t.Parallel()

	workspace := &workspacesv1alpha1.Workspace{ObjectMeta: fixtureMeta(testWorkspaceName)}
	repository := &repositoriesv1alpha1.Repository{ObjectMeta: fixtureMeta("source")}
	deleting := metav1.NewTime(auditNow.Add(-time.Minute))
	repository.DeletionTimestamp = &deleting
	repository.Finalizers = []string{"example.test/hold"}
	repository.Status.Access = &repositoriesv1alpha1.RepositoryAccessStatus{Mode: "mount", Holders: []repositoriesv1alpha1.UsageReference{{Kind: workspaceKind, Name: workspace.Name, UID: workspace.UID, Mode: "mount"}}}
	report := scanReport(t, fixtureClient(t, workspace, repository))
	finding := requireFinding(t, report, "DeletionPending")
	assert.Contains(t, finding.Message, "holders=Workspace/dev (mount)")
	assert.Contains(t, finding.Related, ObjectRef{APIVersion: workspaceAPI, Kind: workspaceKind, Namespace: testNamespace, Name: workspace.Name, UID: workspace.UID})

	g := newGraph(report.Inventory)
	root, ok := g.resolve(ObjectRef{APIVersion: workspaceAPI, Kind: workspaceKind, Namespace: testNamespace, Name: testWorkspaceName})
	require.True(t, ok)

	attributed := false
	for _, incoming := range g.incoming(root) {
		attributed = attributed || (incoming.Target.Kind == "Repository" && incoming.Relation == "referenced-by:"+holderRelation)
	}

	assert.True(t, attributed, "the Repository's published holder links to its Workspace")
}
