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

package rcnode

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"github.com/go-logr/logr"
	"golang.org/x/sync/errgroup"
	"google.golang.org/grpc"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/tools/events"

	"github.com/nekomeowww/rc/internal/rcnode/csiserver"
	"github.com/nekomeowww/rc/internal/rcnode/hostmount"
	hotmountctrl "github.com/nekomeowww/rc/internal/rcnode/hotmount"
	"github.com/nekomeowww/rc/internal/rcnode/nodestate"
	"github.com/nekomeowww/rc/pkg/opshttp"
)

// Config configures rc-node. Every path is a path in rc-node's mount
// namespace; KubeletDir must be the same path as on the host, mounted with
// Bidirectional propagation, so mounts rc-node makes below it reach kubelet
// and the Workspace containers.
type Config struct {
	// NodeName is the node rc-node serves.
	NodeName string
	// CSIEndpoint is the unix:// address the CSI Identity and Node
	// services listen on.
	CSIEndpoint string
	// KubeletDir is the kubelet root directory.
	KubeletDir string
	// StateDir holds the bus directories and the mount records.
	StateDir string
	// CRIEndpoint is the unix:// address of the CRI runtime service.
	CRIEndpoint string
	// HealthListen is the address of /healthz; empty disables it.
	HealthListen string
	// RESTConfig is the Kubernetes client configuration.
	RESTConfig *rest.Config
	// Log receives rc-node's logs.
	Log logr.Logger
}

// NOTICE: with hostPID the node's /proc is rc-node's /proc, so a host PID
// from CRI names the container process there.
const procRoot = "/proc"

// Run serves the CSI services, reconciles the hot mounts of the Workspace
// Pods on the node, and releases carrier Pods until ctx ends.
func Run(ctx context.Context, cfg Config) error {
	if cfg.NodeName == "" {
		return errors.New("node name is required")
	}

	client, err := kubernetes.NewForConfig(cfg.RESTConfig)
	if err != nil {
		return fmt.Errorf("create Kubernetes client: %w", err)
	}

	store, err := nodestate.NewRecordStore(cfg.StateDir)
	if err != nil {
		return err
	}

	volumes, err := nodestate.NewVolumeStore(cfg.StateDir)
	if err != nil {
		return err
	}

	cri, err := hotmountctrl.NewCRIClient(cfg.CRIEndpoint)
	if err != nil {
		return err
	}
	defer func() { _ = cri.Close() }()

	factory := informers.NewSharedInformerFactoryWithOptions(client, 0, informers.WithTweakListOptions(func(options *metav1.ListOptions) {
		options.FieldSelector = fields.OneTermEqualSelector("spec.nodeName", cfg.NodeName).String()
	}))
	podInformer := factory.Core().V1().Pods()

	broadcaster := events.NewBroadcaster(&events.EventSinkImpl{Interface: client.EventsV1()})

	broadcaster.StartRecordingToSink(ctx.Done())
	defer broadcaster.Shutdown()

	busLock := new(nodestate.BusLock)
	mounts := hostmount.New()

	ctrl, err := hotmountctrl.New(hotmountctrl.Config{
		Log:        cfg.Log,
		NodeName:   cfg.NodeName,
		KubeletDir: cfg.KubeletDir,
		ProcRoot:   procRoot,
		Client:     client,
		Pods:       podInformer.Lister(),
		Mounts:     mounts,
		Runtime:    cri,
		Recorder:   broadcaster.NewRecorder(scheme.Scheme, hotmountctrl.FieldManager),
		Store:      store,
		BusLock:    busLock,
	})
	if err != nil {
		return err
	}

	_, err = podInformer.Informer().AddEventHandler(ctrl.EventHandler())
	if err != nil {
		return fmt.Errorf("watch Pods: %w", err)
	}

	listener, err := csiserver.Listen(cfg.CSIEndpoint)
	if err != nil {
		return err
	}

	server := csiserver.New(csiserver.Config{
		NodeName: cfg.NodeName,
		StateDir: cfg.StateDir,
		Mounts:   mounts,
		Volumes:  volumes,
		BusLock:  busLock,
		Log:      cfg.Log,
	})

	var ready atomic.Bool

	group, groupCtx := errgroup.WithContext(ctx)

	group.Go(func() error {
		err := server.Serve(listener)
		if err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			return fmt.Errorf("serve CSI services: %w", err)
		}

		return nil
	})
	group.Go(func() error {
		<-groupCtx.Done()
		server.GracefulStop()

		return nil
	})

	if cfg.HealthListen != "" {
		health := opshttp.New(cfg.HealthListen, opshttp.WithReadinessCheck(ready.Load))
		group.Go(func() error {
			return health.Start(groupCtx)
		})
	}

	group.Go(func() error {
		factory.Start(groupCtx.Done())

		if !cache.WaitForCacheSync(groupCtx.Done(), podInformer.Informer().HasSynced) {
			// The group is stopping: either ctx ended, which is a clean
			// shutdown, or another member failed and reports its own error.
			return nil
		}

		ctrl.EnqueueRecords()
		ready.Store(true)
		cfg.Log.Info("Started rc-node", "node", cfg.NodeName, "csiEndpoint", cfg.CSIEndpoint)
		ctrl.Run(groupCtx)

		return nil
	})

	err = group.Wait()

	factory.Shutdown()

	if err != nil {
		return fmt.Errorf("run rc-node: %w", err)
	}

	return nil
}
