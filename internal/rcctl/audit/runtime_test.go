package audit

import (
	"context"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/yaml"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	"github.com/nekomeowww/rc/internal/testutil/k8stest"
	"github.com/nekomeowww/rc/pkg/k8s/runtimedef"
)

const (
	testManagerNamespace = "rc-system"
	testPoolKey          = "pool.example.com/name"
	testDevice           = "phone"
)

var testManagerConfig = ManagerConfigRef{Namespace: testManagerNamespace, Name: "rc-manager-config", Key: "config.yaml"}

// testDeviceDefinition is a minimal valid DeviceDefinition for the resolver.
const testDeviceDefinition = `
apiVersion: devices.rc.ayaka.io/v1alpha1
kind: DeviceDefinition
metadata:
  name: phone-sim
  generation: 1
spec:
  platform: AppleiOS
  displayName: Phone Simulator
  model: phone
  os:
    name: iOS
    version: "27.2"
    build: 24B91016s
  image: registry.example.com/rc/x86sim:test
  driver:
    x86sim:
      fidelity: Fast
      displayPort: 7380
`

func runtimeClient(t *testing.T, objects ...client.Object) client.WithWatch {
	t.Helper()

	scheme := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{configsv1alpha1.AddToScheme, devicesv1alpha1.AddToScheme, workspacesv1alpha1.AddToScheme, corev1.AddToScheme} {
		require.NoError(t, add(scheme))
	}

	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

type definitionOption func(*configsv1alpha1.RuntimeDefinition)

func withNodeSelector(key, value string) definitionOption {
	return func(def *configsv1alpha1.RuntimeDefinition) {
		def.Spec.Pod = &runtimedef.PodRequirements{NodeSelector: map[string]string{key: value}}
	}
}

func withWhen(expression string) definitionOption {
	return func(def *configsv1alpha1.RuntimeDefinition) { def.Spec.Match.When = expression }
}

// accepted marks the definition Accepted=True at its generation, as a
// RuntimeDefinition controller does.
func accepted() definitionOption {
	return func(def *configsv1alpha1.RuntimeDefinition) { k8stest.AcceptRuntimeDefinition(def) }
}

func notAccepted(message string) definitionOption {
	return func(def *configsv1alpha1.RuntimeDefinition) { k8stest.RejectRuntimeDefinition(def, message) }
}

func runtimeDefinition(name string, priority int32, opts ...definitionOption) *configsv1alpha1.RuntimeDefinition {
	def := &configsv1alpha1.RuntimeDefinition{
		Name:       name,
		Generation: 1,
		UID:        types.UID(name + "-uid"),
		Spec:       configsv1alpha1.RuntimeDefinitionSpec{Priority: priority},
	}
	for _, opt := range opts {
		opt(def)
	}

	return def
}

func runtimeWorkspace(nodeSelector map[string]string) *workspacesv1alpha1.Workspace {
	return &workspacesv1alpha1.Workspace{
		Name:      testWorkspaceName,
		Namespace: testNamespace,
		UID:       testWorkspaceName + "-uid",
		Spec:      workspacesv1alpha1.WorkspaceSpec{NodeSelector: nodeSelector},
	}
}

func runtimeDevice(t *testing.T) []client.Object {
	t.Helper()

	definition := new(devicesv1alpha1.DeviceDefinition)
	require.NoError(t, yaml.UnmarshalStrict([]byte(testDeviceDefinition), definition))

	device := &devicesv1alpha1.Device{
		Name:      testDevice,
		Namespace: testNamespace,
		UID:       testDevice + "-uid",
		Spec:      devicesv1alpha1.DeviceSpec{DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{Name: definition.Name}},
	}

	return []client.Object{definition, device}
}

func managerConfigMap(config string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		Name:      testManagerConfig.Name,
		Namespace: testManagerNamespace,
		Data:      map[string]string{testManagerConfig.Key: config},
	}
}

func scanRuntime(t *testing.T, kube client.Reader) RuntimeReport {
	t.Helper()

	report, err := ScanRuntime(t.Context(), kube, testNamespace, testManagerConfig)
	require.NoError(t, err)

	return report
}

func runtimeFindings(report RuntimeReport, code string) []Finding {
	return lo.Filter(report.Findings, func(finding Finding, _ int) bool { return finding.Code == code })
}

func requireRuntimeFinding(t *testing.T, report RuntimeReport, code, resource string) Finding {
	t.Helper()

	finding, ok := lo.Find(report.Findings, func(finding Finding) bool {
		return finding.Code == code && finding.Resource.Name == resource
	})
	require.True(t, ok, "expected %s on %s, got %+v", code, resource, report.Findings)

	return finding
}

func relatedNames(finding Finding) []string {
	return lo.Map(finding.Related, func(ref ObjectRef, _ int) string { return ref.Name })
}

func TestScanRuntimeResolution(t *testing.T) {
	t.Parallel()

	t.Run("reports a tie at the highest priority and names the tied definitions", func(t *testing.T) {
		t.Parallel()

		report := scanRuntime(t, runtimeClient(t,
			runtimeDefinition("beta", 10, accepted()),
			runtimeDefinition("alpha", 10, accepted()),
			runtimeWorkspace(nil),
		))

		finding := requireRuntimeFinding(t, report, CodeRuntimeDefinitionTie, testWorkspaceName)
		assert.Equal(t, severityWarning, finding.Severity)
		assert.Contains(t, finding.Message, `"alpha", "beta"`)
		assert.Equal(t, []string{"alpha", "beta"}, relatedNames(finding))
		assert.Equal(t, runtimeDefinitionKind, finding.Related[0].Kind)
		assert.Empty(t, runtimeFindings(report, CodeRuntimeDefinitionStacking), "a tie is reported once")
	})

	t.Run("reports a nodeSelector that conflicts with the applied definition", func(t *testing.T) {
		t.Parallel()

		report := scanRuntime(t, runtimeClient(t,
			runtimeDefinition("pool-a", 10, accepted(), withNodeSelector(testPoolKey, "a")),
			runtimeWorkspace(map[string]string{testPoolKey: "b"}),
		))

		finding := requireRuntimeFinding(t, report, CodeRuntimeSchedulingConflict, testWorkspaceName)
		assert.Contains(t, finding.Message, "spec.nodeSelector["+testPoolKey+"]")
		assert.Equal(t, []string{"pool-a"}, relatedNames(finding))
	})

	t.Run("does not report a nodeSelector key the definition and the workload agree on", func(t *testing.T) {
		t.Parallel()

		report := scanRuntime(t, runtimeClient(t,
			runtimeDefinition("pool-a", 10, accepted(), withNodeSelector(testPoolKey, "a")),
			runtimeWorkspace(map[string]string{testPoolKey: "a"}),
		))

		assert.Empty(t, runtimeFindings(report, CodeRuntimeSchedulingConflict))
	})

	t.Run("reports a workload that several definitions select", func(t *testing.T) {
		t.Parallel()

		report := scanRuntime(t, runtimeClient(t,
			runtimeDefinition("high", 20, accepted()),
			runtimeDefinition("low", 10, accepted(), withNodeSelector(testPoolKey, "a")),
			runtimeDefinition("gpu-only", 30, accepted(), withWhen("hasGPU")),
			runtimeWorkspace(nil),
		))

		finding := requireRuntimeFinding(t, report, CodeRuntimeDefinitionStacking, testWorkspaceName)
		assert.Contains(t, finding.Message, "high (priority 20), low (priority 10)")
		assert.Contains(t, finding.Message, "only high applies")
		assert.Equal(t, []string{"high", "low"}, relatedNames(finding))
	})

	t.Run("reports nothing for a workload one definition selects", func(t *testing.T) {
		t.Parallel()

		report := scanRuntime(t, runtimeClient(t,
			managerConfigMap(""),
			runtimeDefinition("only", 10, accepted()),
			runtimeWorkspace(nil),
		))

		assert.Empty(t, report.Findings)
	})

	t.Run("checks Devices with the same resolver", func(t *testing.T) {
		t.Parallel()

		objects := append(runtimeDevice(t),
			runtimeDefinition("beta", 10, accepted()),
			runtimeDefinition("alpha", 10, accepted()),
		)

		report := scanRuntime(t, runtimeClient(t, objects...))

		finding := requireRuntimeFinding(t, report, CodeRuntimeDefinitionTie, testDevice)
		assert.Equal(t, deviceKind, finding.Resource.Kind)
		assert.Contains(t, finding.Message, `"alpha", "beta"`)
	})

	t.Run("reports Device stacking", func(t *testing.T) {
		t.Parallel()

		objects := append(runtimeDevice(t),
			runtimeDefinition("high", 20, accepted()),
			runtimeDefinition("low", 10, accepted()),
		)

		report := scanRuntime(t, runtimeClient(t, objects...))

		finding := requireRuntimeFinding(t, report, CodeRuntimeDefinitionStacking, testDevice)
		assert.Equal(t, []string{"high", "low"}, relatedNames(finding))
	})

	// ROOT CAUSE:
	//
	// checkDevice dropped every devices.PlanRuntime rejection whose reason
	// was not a resolver reason, and with it the candidates. A Device whose
	// volume mode only a lower-priority definition enabled failed planning
	// with UnsupportedVolumeMode once only the winner applies, and doctor
	// reported neither the rejection nor the stacking it relied on.
	//
	// PlanRuntime's rejection now carries the resolver's candidates, and
	// doctor reports every Device planning rejection and the stacking.
	t.Run("reports a Device rejection and the stacking it relied on", func(t *testing.T) {
		t.Parallel()

		objects := runtimeDevice(t)
		device := objects[1].(*devicesv1alpha1.Device)
		device.Spec.RuntimeClassName = ptr.To("sysbox-runc")
		device.Spec.Storage = &devicesv1alpha1.DeviceStorageSpec{VolumeMode: ptr.To(corev1.PersistentVolumeBlock)}

		block := runtimeDefinition("block", 10, accepted())
		block.Spec.Capabilities = &runtimedef.Capabilities{
			Storage: &runtimedef.StorageCapability{
				Volume: runtimedef.NewStorageVolumeCapability(corev1.PersistentVolumeFilesystem, corev1.PersistentVolumeBlock),
			},
		}

		objects = append(objects, block, runtimeDefinition("placement", 20, accepted(), withNodeSelector("topology.example.com/zone", "zone-a")))

		report := scanRuntime(t, runtimeClient(t, objects...))

		rejected := requireRuntimeFinding(t, report, CodeRuntimeResolutionRejected, testDevice)
		assert.Contains(t, rejected.Message, "UnsupportedVolumeMode")
		assert.Equal(t, []string{"placement", "block"}, relatedNames(rejected))

		stacking := requireRuntimeFinding(t, report, CodeRuntimeDefinitionStacking, testDevice)
		assert.Equal(t, []string{"placement", "block"}, relatedNames(stacking))
	})

	t.Run("skips a Workspace that is being deleted", func(t *testing.T) {
		t.Parallel()

		deleting := runtimeWorkspace(nil)
		deleting.DeletionTimestamp = new(metav1.NewTime(auditNow))
		deleting.Finalizers = []string{"example.com/hold"}

		report := scanRuntime(t, runtimeClient(t,
			runtimeDefinition("beta", 10, accepted()),
			runtimeDefinition("alpha", 10, accepted()),
			deleting,
		))

		assert.Empty(t, runtimeFindings(report, CodeRuntimeDefinitionTie))
	})
}

func TestScanRuntimeDefinitions(t *testing.T) {
	t.Parallel()

	t.Run("validates a definition the cluster never validated as this version will", func(t *testing.T) {
		t.Parallel()

		report := scanRuntime(t, runtimeClient(t,
			runtimeDefinition("beta", 10),
			runtimeDefinition("alpha", 10),
			runtimeWorkspace(nil),
		))

		finding := requireRuntimeFinding(t, report, CodeRuntimeDefinitionNotValidated, "alpha")
		assert.Equal(t, severityInfo, finding.Severity)
		requireRuntimeFinding(t, report, CodeRuntimeDefinitionNotValidated, "beta")
		requireRuntimeFinding(t, report, CodeRuntimeDefinitionTie, testWorkspaceName)
	})

	t.Run("reports an invalid definition and leaves it out of resolution", func(t *testing.T) {
		t.Parallel()

		report := scanRuntime(t, runtimeClient(t,
			runtimeDefinition("broken", 20, accepted(), withWhen("labels[")),
			runtimeDefinition("valid", 10, accepted()),
			runtimeWorkspace(nil),
		))

		finding := requireRuntimeFinding(t, report, CodeRuntimeDefinitionInvalid, "broken")
		assert.Contains(t, finding.Message, "spec.match.when")
		assert.Empty(t, runtimeFindings(report, CodeRuntimeDefinitionStacking), "an invalid definition is not a candidate")
	})

	t.Run("reports Accepted=False from the cluster for a definition valid here", func(t *testing.T) {
		t.Parallel()

		report := scanRuntime(t, runtimeClient(t,
			runtimeDefinition("rejected", 10, notAccepted("spec.match.when: unknown variable")),
		))

		finding := requireRuntimeFinding(t, report, CodeRuntimeDefinitionNotAccepted, "rejected")
		assert.Contains(t, finding.Message, "unknown variable")
	})

	t.Run("reports a condition from an older generation as not validated", func(t *testing.T) {
		t.Parallel()

		def := runtimeDefinition("edited", 10, accepted())
		def.Generation = 2

		report := scanRuntime(t, runtimeClient(t, def))

		finding := requireRuntimeFinding(t, report, CodeRuntimeDefinitionNotValidated, "edited")
		assert.Contains(t, finding.Message, "generation 2")
	})
}

func TestScanRuntimeManagerConfig(t *testing.T) {
	t.Parallel()

	t.Run("reports removed docker placement and still checks the rest", func(t *testing.T) {
		t.Parallel()

		report := scanRuntime(t, runtimeClient(t,
			managerConfigMap("docker:\n  nodeSelector:\n    "+testPoolKey+": docker\n  tolerations:\n    - key: docker\n      operator: Exists\n"),
			runtimeDefinition("beta", 10, accepted()),
			runtimeDefinition("alpha", 10, accepted()),
			runtimeWorkspace(nil),
		))

		finding := requireRuntimeFinding(t, report, CodeLegacyDockerPlacement, testManagerConfig.Name)
		assert.Equal(t, configMapKind, finding.Resource.Kind)
		assert.Equal(t, testManagerNamespace, finding.Resource.Namespace)
		assert.Contains(t, finding.Message, "docker.nodeSelector and docker.tolerations")
		assert.Empty(t, runtimeFindings(report, CodeManagerConfigUnavailable), "the rest of the document still decodes")
		requireRuntimeFinding(t, report, CodeRuntimeDefinitionTie, testWorkspaceName)
	})

	t.Run("does not report docker settings that remain", func(t *testing.T) {
		t.Parallel()

		report := scanRuntime(t, runtimeClient(t, managerConfigMap("docker:\n  runtimeClass: sysbox-runc\n")))

		assert.Empty(t, report.Findings)
	})

	t.Run("uses the built-in defaults when the ConfigMap is missing", func(t *testing.T) {
		t.Parallel()

		report := scanRuntime(t, runtimeClient(t,
			runtimeDefinition("beta", 10, accepted()),
			runtimeDefinition("alpha", 10, accepted()),
			runtimeWorkspace(nil),
		))

		requireRuntimeFinding(t, report, CodeManagerConfigUnavailable, testManagerConfig.Name)
		requireRuntimeFinding(t, report, CodeRuntimeDefinitionTie, testWorkspaceName)
	})

	t.Run("uses the built-in defaults when the document is invalid", func(t *testing.T) {
		t.Parallel()

		report := scanRuntime(t, runtimeClient(t, managerConfigMap("unknownField: true\n")))

		finding := requireRuntimeFinding(t, report, CodeManagerConfigUnavailable, testManagerConfig.Name)
		assert.Contains(t, finding.Message, "invalid for this rc version")
	})
}

func TestScanRuntimeVisibility(t *testing.T) {
	t.Parallel()

	t.Run("records a list it could not read", func(t *testing.T) {
		t.Parallel()

		base := runtimeClient(t, runtimeWorkspace(nil))
		kube := interceptor.NewClient(base, interceptor.Funcs{List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			if _, ok := list.(*devicesv1alpha1.DeviceList); ok {
				return apierrors.NewForbidden(schema.GroupResource{Group: "devices.rc.ayaka.io", Resource: "devices"}, "", assert.AnError)
			}

			return c.List(ctx, list, opts...)
		}})

		report := scanRuntime(t, kube)

		observation, ok := lo.Find(report.Coverage, func(o Observation) bool { return o.Kind == deviceKind })
		require.True(t, ok)
		assert.False(t, observation.Complete)
		assert.NotEmpty(t, observation.Error)

		workspaces, ok := lo.Find(report.Coverage, func(o Observation) bool { return o.Kind == workspaceKind })
		require.True(t, ok)
		assert.True(t, workspaces.Complete)
	})

	t.Run("returns cancellation", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		_, err := ScanRuntime(ctx, runtimeClient(t), testNamespace, testManagerConfig)
		require.ErrorIs(t, err, context.Canceled)
	})
}
