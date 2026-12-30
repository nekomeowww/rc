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
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/container-storage-interface/spec/lib/go/csi"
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

	store, err := newRecordStore(filepath.Join(cfg.StateDir, recordsDir))
	if err != nil {
		return err
	}

	cri, err := newCRIClient(cfg.CRIEndpoint)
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

	busLock := new(sync.Mutex)
	mounts := newMounter()

	ctrl, err := newController(controllerConfig{
		log:        cfg.Log,
		nodeName:   cfg.NodeName,
		kubeletDir: cfg.KubeletDir,
		procRoot:   procRoot,
		client:     client,
		pods:       podInformer.Lister(),
		mounts:     mounts,
		cri:        cri,
		recorder:   broadcaster.NewRecorder(scheme.Scheme, fieldManager),
		store:      store,
		busLock:    busLock,
	})
	if err != nil {
		return err
	}

	_, err = podInformer.Informer().AddEventHandler(ctrl.eventHandler())
	if err != nil {
		return fmt.Errorf("watch Pods: %w", err)
	}

	listener, err := listenUnix(cfg.CSIEndpoint)
	if err != nil {
		return err
	}

	server := grpc.NewServer(grpc.UnaryInterceptor(logCalls(cfg.Log)))
	csi.RegisterIdentityServer(server, identityServer{})
	csi.RegisterNodeServer(server, &nodeServer{
		nodeName: cfg.NodeName,
		stateDir: cfg.StateDir,
		mounts:   mounts,
		busLock:  busLock,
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

		ctrl.enqueueRecords()
		ready.Store(true)
		cfg.Log.Info("Started rc-node", "node", cfg.NodeName, "csiEndpoint", cfg.CSIEndpoint)
		ctrl.run(groupCtx)

		return nil
	})

	err = group.Wait()

	factory.Shutdown()

	if err != nil {
		return fmt.Errorf("run rc-node: %w", err)
	}

	return nil
}

// listenUnix listens on a unix:// endpoint, replacing a socket a previous
// run left behind.
func listenUnix(endpoint string) (net.Listener, error) {
	socket, ok := strings.CutPrefix(endpoint, "unix://")
	if !ok || !filepath.IsAbs(socket) {
		return nil, errors.New("CSI endpoint " + endpoint + " is not a unix:// address with an absolute path")
	}

	err := os.MkdirAll(filepath.Dir(socket), 0o750)
	if err != nil {
		return nil, fmt.Errorf("create CSI socket directory: %w", err)
	}

	err = os.Remove(socket)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("remove stale CSI socket: %w", err)
	}

	var config net.ListenConfig

	listener, err := config.Listen(context.Background(), "unix", socket)
	if err != nil {
		return nil, fmt.Errorf("listen on CSI socket: %w", err)
	}

	return listener, nil
}
