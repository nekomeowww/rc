package audit

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	coordinationv1 "k8s.io/api/coordination/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

const testWorktree = "code"

const testWorkspaceName = "dev"

const testNamespace = "audit"

var auditNow = time.Date(2026, 10, 6, 12, 0, 0, 0, time.UTC)

func fixtureClient(t *testing.T, objects ...client.Object) client.WithWatch {
	t.Helper()

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{repositoriesv1alpha1.AddToScheme, workspacesv1alpha1.AddToScheme, corev1.AddToScheme, batchv1.AddToScheme, coordinationv1.AddToScheme} {
		require.NoError(t, add(scheme))
	}

	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func fixtureMeta(name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{Name: name, Namespace: testNamespace, UID: types.UID(name + "-uid"), CreationTimestamp: metav1.NewTime(auditNow.Add(-30 * 24 * time.Hour))}
}

func terminalRecord(name string) *workspacesv1alpha1.WorkspaceExec {
	finished := metav1.NewTime(auditNow.Add(-14 * 24 * time.Hour))
	metadata := fixtureMeta(name)
	controller := true
	metadata.Finalizers = []string{workspaceExecFinalizer}
	metadata.OwnerReferences = []metav1.OwnerReference{{APIVersion: workspaceAPI, Kind: workspaceKind, Name: testWorkspaceName, UID: "dev-uid", Controller: &controller}}

	return &workspacesv1alpha1.WorkspaceExec{ObjectMeta: metadata, Spec: workspacesv1alpha1.WorkspaceExecSpec{TargetRef: workspacesv1alpha1.WorkspaceExecTargetReference{Kind: workspacesv1alpha1.WorkspaceExecTargetWorkspace, Name: testWorkspaceName}}, Status: workspacesv1alpha1.WorkspaceExecStatus{Phase: workspacesv1alpha1.WorkspaceExecPhaseSucceeded, CompletedAt: &finished}}
}

func scanReport(t *testing.T, kube client.Client) Report {
	t.Helper()
	report, err := Scan(t.Context(), kube, testNamespace, DefaultPolicy(), auditNow)
	require.NoError(t, err)

	return report
}

func requireFinding(t *testing.T, report Report, code string) Finding {
	t.Helper()

	for _, finding := range report.Findings {
		if finding.Code == code {
			return finding
		}
	}

	t.Fatalf("expected %s, findings: %+v", code, report.Findings)

	return Finding{}
}
