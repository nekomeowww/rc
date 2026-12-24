package workspaces

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
	clioutput "github.com/nekomeowww/rc/pkg/output"
)

var updateGolden = flag.Bool("update", false, "Rewrite the golden files of the get tests")

var getTestTime = metav1.NewTime(time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC))

func assertGolden(t *testing.T, name string, actual []byte) {
	t.Helper()

	golden := filepath.Join("testdata", name)
	if *updateGolden {
		require.NoError(t, os.MkdirAll(filepath.Dir(golden), 0o755))
		require.NoError(t, os.WriteFile(golden, actual, 0o644))
	}

	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	assert.Equal(t, string(want), string(actual))
}

func getTestCondition(condition, status metav1.ConditionStatus, reason, message string) metav1.Condition {
	return metav1.Condition{Type: string(condition), Status: status, Reason: reason, Message: message, ObservedGeneration: 2, LastTransitionTime: getTestTime}
}

func getTestWorkspace() *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name:              "dev",
		Namespace:         "team-a",
		Generation:        2,
		CreationTimestamp: getTestTime,
		Spec: workspacesv1alpha1.WorkspaceSpec{
			DesiredState: workspacesv1alpha1.WorkspaceDesiredStateRunning,
			Image:        "registry.example.com/rc/runner:v2",
		},
		Status: workspacesv1alpha1.WorkspaceStatus{
			ObservedGeneration: 2,
			PodName:            "dev-runtime",
			RuntimeImage:       "registry.example.com/rc/runner:v1",
			Runtime: &runtimedef.ResolvedRuntime{
				Definition:   &runtimedef.AppliedDefinition{Name: "sysbox", Generation: 4},
				Fingerprint:  "5f3a9c2e7b1d4a6f8e0c2b4d6f8a0c2e4b6d8f0a2c4e6b8d0f2a4c6e8b0d2f4a",
				Features:     []runtimedef.EnabledFeature{{Name: runtimedef.FeatureDocker, Mode: string(runtimedef.DockerModeUnprivileged)}},
				FeatureGates: []string{"docker.allowUnsafeDefaultRuntime"},
				Skipped:      []runtimedef.SkippedDefinition{{Name: "canary", Reason: "RuntimeDefinition generation 2 has not been validated yet"}},
			},
		},
	}
}

func TestWorkspaceDetails(t *testing.T) {
	t.Parallel()

	t.Run("shows the Resolved Runtime of a running Workspace whose pinned definition advanced", func(t *testing.T) {
		t.Parallel()

		workspace := getTestWorkspace()
		workspace.Status.Conditions = []metav1.Condition{
			getTestCondition(workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionTrue, "WorkspaceReady", "Workspace is ready"),
			getTestCondition(workspacesv1alpha1.WorkspaceConditionRuntimeResolved, metav1.ConditionTrue, "Resolved", "Workspace runtime resolves to RuntimeDefinition sysbox"),
			getTestCondition(workspacesv1alpha1.WorkspaceConditionOutdated, metav1.ConditionTrue, workspacesv1alpha1.WorkspaceReasonRuntimeDefinitionAdvanced,
				"Workspace runtime Pod runs an older runtime plan than RuntimeDefinition sysbox; the Pod keeps running until it is recreated for another reason"),
		}

		output := new(bytes.Buffer)
		require.NoError(t, (&clioutput.Options{}).PrintDetails(output, workspace, nil, workspaceDetailFields(workspace)))

		assertGolden(t, "get-runtime-resolved.golden", output.Bytes())
	})

	t.Run("shows a Workspace on Hold that keeps its recorded runtime", func(t *testing.T) {
		t.Parallel()

		workspace := getTestWorkspace()
		workspace.Status.Conditions = []metav1.Condition{
			getTestCondition(workspacesv1alpha1.WorkspaceConditionReady, metav1.ConditionTrue, "WorkspaceReady", "Workspace is ready"),
			getTestCondition(workspacesv1alpha1.WorkspaceConditionRuntimeResolved, metav1.ConditionFalse, "RuntimeDefinitionTie",
				`RuntimeDefinitions "sysbox", "sysbox-v2" select this workload at the same priority 10; exactly one must have the highest priority`),
			getTestCondition(workspacesv1alpha1.WorkspaceConditionOutdated, metav1.ConditionFalse, "Current", "Workspace uses its desired image"),
		}

		output := new(bytes.Buffer)
		require.NoError(t, (&clioutput.Options{}).PrintDetails(output, workspace, nil, workspaceDetailFields(workspace)))

		assertGolden(t, "get-runtime-hold.golden", output.Bytes())
	})
}
