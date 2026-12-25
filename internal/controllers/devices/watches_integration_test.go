//go:build integration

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

package devices_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	resourcev1 "k8s.io/api/resource/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/cache"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	devicectrl "github.com/nekomeowww/rc/internal/controllers/devices/device"
	devicewarmpoolctrl "github.com/nekomeowww/rc/internal/controllers/devices/devicewarmpool"
	"github.com/nekomeowww/rc/internal/managerconfig"
	configobj "github.com/nekomeowww/rc/internal/objects/configs"
	deviceobj "github.com/nekomeowww/rc/internal/objects/devices"
	"github.com/nekomeowww/rc/internal/testutil/workspacetest"
	"github.com/nekomeowww/rc/pkg/k8s/devicedef"
	"github.com/nekomeowww/rc/pkg/k8s/volumeclaim"
)

const (
	waitTimeout  = 15 * time.Second
	waitInterval = 100 * time.Millisecond
)

// errNoLifecycle stands in for the Device lifecycle service: no Pod runs
// under envtest.
var errNoLifecycle = errors.New("no lifecycle service under envtest")

func TestMain(m *testing.M) {
	ctrllog.SetLogger(logr.Discard())
	os.Exit(m.Run())
}

func newScheme(t *testing.T) *runtime.Scheme {
	t.Helper()

	scheme := runtime.NewScheme()
	require.NoError(t, clientgoscheme.AddToScheme(scheme))
	require.NoError(t, resourcev1.AddToScheme(scheme))
	require.NoError(t, configsv1alpha1.AddToScheme(scheme))
	require.NoError(t, devicesv1alpha1.AddToScheme(scheme))

	return scheme
}

// startEnv starts an API server and a manager that runs the Device and
// DeviceWarmPool controllers with the production Secret cache filter, and
// returns a direct client.
func startEnv(t *testing.T) client.Client {
	t.Helper()

	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{filepath.Join("..", "..", "..", "config", "crd", "bases")},
		ErrorIfCRDPathMissing: true,
	}
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		entries, _ := os.ReadDir(filepath.Join("..", "..", "..", "bin", "k8s"))
		for _, entry := range entries {
			if entry.IsDir() {
				env.BinaryAssetsDirectory = filepath.Join("..", "..", "..", "bin", "k8s", entry.Name())
			}
		}
	}

	cfg, err := env.Start()
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, env.Stop()) })

	scheme := newScheme(t)

	mgr, err := ctrl.NewManager(cfg, ctrl.Options{
		Scheme:  scheme,
		Metrics: metricsserver.Options{BindAddress: "0"},
		Cache: cache.Options{
			ByObject: map[client.Object]cache.ByObject{
				&corev1.Secret{}: {Label: configobj.SecretCacheSelector()},
				&corev1.Event{}:  {Field: volumeclaim.WarningEventCacheSelector()},
			},
		},
		Controller: config.Controller{SkipNameValidation: ptr.To(true)},
	})
	require.NoError(t, err)

	store := workspacetest.NewManagerConfigStore(t, func(cfg *managerconfig.ManagerConfig) {
		cfg.GPU.Mode = managerconfig.GPUModeDRA
		cfg.GPU.DRA = &managerconfig.GPUDRAConfig{DeviceClassName: "gpu.example.com"}
	})

	require.NoError(t, (&devicectrl.DeviceReconciler{
		Client: mgr.GetClient(),
		Scheme: scheme,
		Config: store,
		NewLifecycleClient: func(string, string) (devicectrl.LifecycleClient, error) {
			return nil, errNoLifecycle
		},
	}).SetupWithManager(mgr))
	require.NoError(t, (&devicewarmpoolctrl.DeviceWarmPoolReconciler{
		Client: mgr.GetClient(),
		Scheme: scheme,
		Config: store,
	}).SetupWithManager(mgr))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)

	go func() { done <- mgr.Start(ctx) }()

	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-done)
	})

	direct, err := client.New(cfg, client.Options{Scheme: scheme})
	require.NoError(t, err)

	return direct
}

func newNamespace(t *testing.T, c client.Client) string {
	t.Helper()

	ns := &corev1.Namespace{GenerateName: "devices-"}
	require.NoError(t, c.Create(t.Context(), ns))

	return ns.Name
}

func deviceDefinition() *devicesv1alpha1.DeviceDefinition {
	return &devicesv1alpha1.DeviceDefinition{
		Name: "iphone-duo-ios-27-2",
		Spec: devicesv1alpha1.DeviceDefinitionSpec{
			Platform: devicesv1alpha1.DevicePlatformAppleiOS,
			Driver: devicedef.DriverConfig{
				X86Sim: &devicedef.X86SimDriverConfig{
					Fidelity:    devicedef.FidelityFast,
					DisplayPort: 7380,
					NonRoot:     ptr.To(true),
				},
			},
			DisplayName: "iPhone Duo (iOS 27.2)",
			Model:       "iphone-duo",
			OS: devicedef.OSInfo{
				Name:    "iOS",
				Version: "27.2",
				Build:   "24B91016s",
			},
			Image: "registry.example.com/rc/x86sim:0.13.1",
			Endpoints: []devicedef.EndpointSpec{
				{
					Name:      "stream",
					Protocol:  devicedef.EndpointProtocolStream,
					Transport: devicedef.EndpointTransportWebSocket,
					Port:      7380,
				},
			},
			FormFactor: devicedef.FormFactor{
				Category: devicedef.FormCategoryPhone,
			},
		},
	}
}

// takeOver makes obj controlled by a foreign ConfigMap, as another
// controller that owns the same name would.
func takeOver(t *testing.T, c client.Client, obj client.Object) {
	t.Helper()

	owner := &corev1.ConfigMap{GenerateName: "foreign-", Namespace: obj.GetNamespace()}
	require.NoError(t, c.Create(t.Context(), owner))

	require.NoError(t, c.Get(t.Context(), client.ObjectKeyFromObject(obj), obj))
	obj.SetOwnerReferences([]metav1.OwnerReference{
		{
			APIVersion: "v1",
			Kind:       "ConfigMap",
			Name:       owner.Name,
			UID:        owner.UID,
			Controller: ptr.To(true),
		},
	})
	require.NoError(t, c.Update(t.Context(), obj))
}

func conditionReason(c client.Client, obj client.Object, conds func() []metav1.Condition, condType string) func() string {
	return func() string {
		err := c.Get(context.Background(), client.ObjectKeyFromObject(obj), obj)
		if err != nil {
			return err.Error()
		}

		if cond := meta.FindStatusCondition(conds(), condType); cond != nil {
			return cond.Reason
		}

		return ""
	}
}

// controlledBy reports whether the object at key exists and owner controls
// it.
func controlledBy(c client.Client, obj client.Object, owner metav1.Object) func() bool {
	return func() bool {
		err := c.Get(context.Background(), client.ObjectKeyFromObject(obj), obj)
		if err != nil {
			return false
		}

		return metav1.IsControlledBy(obj, owner) && obj.GetDeletionTimestamp() == nil
	}
}

// settle waits until obj has not changed for two seconds, so its controller
// has nothing left to do.
func settle(t *testing.T, c client.Client, obj client.Object) {
	t.Helper()

	last, since := "", time.Now()

	require.Eventually(t, func() bool {
		err := c.Get(context.Background(), client.ObjectKeyFromObject(obj), obj)
		if err != nil {
			return false
		}

		if rv := obj.GetResourceVersion(); rv != last {
			last, since = rv, time.Now()
		}

		return time.Since(since) > 2*time.Second
	}, waitTimeout, waitInterval, "%T %s settles", obj, obj.GetName())
}

func TestOwnershipConflictWatches(t *testing.T) {
	t.Parallel()

	c := startEnv(t)
	require.NoError(t, c.Create(t.Context(), deviceDefinition()))

	// ROOT CAUSE:
	//
	// A Device or DeviceWarmPool that found its child name taken by another
	// owner reported the conflict and waited for a watch event. The only
	// watches on those kinds were Owns handlers, which enqueue the
	// controller owner of the changed object: the foreign owner. Deleting
	// the conflicting object woke that owner, never the waiting one, so it
	// stayed blocked until an unrelated event.
	//
	// A change to a PVC, Service, or ResourceClaimTemplate that another
	// owner controls now wakes the Devices and pools that report an
	// ownership conflict in its namespace.
	t.Run("recreates the Device Service after a foreign Service is deleted", func(t *testing.T) {
		t.Parallel()

		ns := newNamespace(t, c)
		dev := &devicesv1alpha1.Device{
			Name: "duo-service", Namespace: ns,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{Name: deviceDefinition().Name},
			},
		}
		require.NoError(t, c.Create(t.Context(), dev))

		svc := &corev1.Service{Name: deviceobj.DeviceServiceName(dev.Name), Namespace: ns}
		require.Eventually(t, controlledBy(c, svc, dev), waitTimeout, waitInterval, "the Device creates its Service")

		takeOver(t, c, svc)
		require.Eventually(t, func() bool {
			return conditionReason(c, dev, func() []metav1.Condition { return dev.Status.Conditions }, devicesv1alpha1.DeviceConditionEndpointsReady)() == "ServiceConflict"
		}, waitTimeout, waitInterval, "the Device reports the conflict")

		settle(t, c, dev)
		require.NoError(t, c.Delete(t.Context(), svc))

		svc = &corev1.Service{Name: deviceobj.DeviceServiceName(dev.Name), Namespace: ns}
		assert.Eventually(t, controlledBy(c, svc, dev), waitTimeout, waitInterval, "the Device wakes and creates its Service again")
	})

	t.Run("recreates the pool GPU template after a foreign template is deleted", func(t *testing.T) {
		t.Parallel()

		ns := newNamespace(t, c)
		pool := &devicesv1alpha1.DeviceWarmPool{
			Name: "duo-gpu", Namespace: ns,
			Spec: devicesv1alpha1.DeviceWarmPoolSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{Name: deviceDefinition().Name},
				Replicas:      1,
				GPU:           &devicesv1alpha1.DeviceGPU{Count: 1},
			},
		}
		require.NoError(t, c.Create(t.Context(), pool))

		var templates resourcev1.ResourceClaimTemplateList
		require.Eventually(t, func() bool {
			return c.List(context.Background(), &templates, client.InNamespace(ns)) == nil && len(templates.Items) == 1
		}, waitTimeout, waitInterval, "the pool creates its GPU template")

		tmpl := templates.Items[0].DeepCopy()
		takeOver(t, c, tmpl)

		// The pool reports the conflict once it needs the template again,
		// that is, when it has to create a warm replica. Delete its replicas
		// on every poll, not once: the pool may still be creating the first
		// replica after the template, and its cache may still show the
		// template it controlled when the deletion wakes it. Either way it
		// creates a replica without reporting the conflict and then has
		// nothing left to do.
		require.Eventually(t, func() bool {
			var pods corev1.PodList
			if c.List(context.Background(), &pods, client.InNamespace(ns)) != nil {
				return false
			}

			for i := range pods.Items {
				if client.IgnoreNotFound(c.Delete(context.Background(), &pods.Items[i], client.GracePeriodSeconds(0))) != nil {
					return false
				}
			}

			return conditionReason(c, pool, func() []metav1.Condition { return pool.Status.Conditions }, devicesv1alpha1.DeviceWarmPoolConditionReplicasReady)() == "GPUTemplateUnavailable"
		}, waitTimeout, waitInterval, "the pool reports the conflict")

		settle(t, c, pool)
		require.NoError(t, c.Delete(t.Context(), tmpl))

		tmpl = &resourcev1.ResourceClaimTemplate{Name: tmpl.Name, Namespace: ns}
		assert.Eventually(t, controlledBy(c, tmpl, pool), waitTimeout, waitInterval, "the pool wakes and creates its GPU template again")
	})
}

func TestWorkspaceManifestWatch(t *testing.T) {
	t.Parallel()

	c := startEnv(t)
	require.NoError(t, c.Create(t.Context(), deviceDefinition()))

	// ROOT CAUSE:
	//
	// The Workspace devices Secret is shared by every Device attached to the
	// Workspace, so it has no controller owner, and the Device controller
	// watched Secrets only through Owns. Deleting or editing the Secret woke
	// no Device. A Device that does not poll its guest (paused, or still
	// provisioning) left the Workspace without its manifest and token until
	// an unrelated event.
	//
	// A change to a Secret labeled as a Workspace devices Secret now wakes
	// the Devices of its namespace that attach to that Workspace.
	t.Run("restores a deleted Workspace devices Secret", func(t *testing.T) {
		t.Parallel()

		ns := newNamespace(t, c)
		dev := &devicesv1alpha1.Device{
			Name: "duo-manifest", Namespace: ns,
			Spec: devicesv1alpha1.DeviceSpec{
				DefinitionRef: devicesv1alpha1.DeviceDefinitionRef{Name: deviceDefinition().Name},
				Attachments: []devicesv1alpha1.DeviceWorkspaceAttachment{
					{
						WorkspaceName: "ws-manifest",
						Alias:         "primary",
					},
				},
			},
		}
		require.NoError(t, c.Create(t.Context(), dev))

		key := client.ObjectKey{Namespace: ns, Name: deviceobj.WorkspaceDevicesSecretName("ws-manifest")}
		hasToken := func() bool {
			var sec corev1.Secret

			err := c.Get(context.Background(), key, &sec)
			if err != nil {
				return false
			}

			return len(sec.Data["token-primary"]) > 0
		}
		require.Eventually(t, hasToken, waitTimeout, waitInterval, "the Device writes the Workspace devices Secret")

		var sec corev1.Secret
		require.NoError(t, c.Get(t.Context(), key, &sec))
		// The Device must be idle, so that only the Secret's deletion can
		// start its next pass.
		settle(t, c, dev)
		require.NoError(t, c.Delete(t.Context(), &sec))

		assert.Eventually(t, hasToken, waitTimeout, waitInterval, "the Device wakes and writes the Secret again")
	})
}
