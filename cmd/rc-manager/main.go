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

package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"os"
	"time"

	// Import all Kubernetes client auth plugins (e.g. Azure, GCP, OIDC, etc.)
	// to ensure that exec-entrypoint and run can make use of them.
	"github.com/KimMachineGun/automemlimit/memlimit"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"go.opentelemetry.io/otel"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/event"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	devicesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/devices/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	configscontroller "github.com/nekomeowww/rc/internal/controllers/configs"
	devicescontroller "github.com/nekomeowww/rc/internal/controllers/devices"
	needycontroller "github.com/nekomeowww/rc/internal/controllers/needy"
	repositoriescontroller "github.com/nekomeowww/rc/internal/controllers/repositories"
	workspacescontroller "github.com/nekomeowww/rc/internal/controllers/workspaces"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/metrics"
	"github.com/nekomeowww/rc/internal/storagearchive"
	"github.com/nekomeowww/rc/internal/version"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
	"github.com/nekomeowww/rc/pkg/telemetry"
	// +kubebuilder:scaffold:imports
)

var (
	scheme   = newScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func newScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	utilruntime.Must(clientgoscheme.AddToScheme(s))

	utilruntime.Must(configsv1alpha1.AddToScheme(s))
	utilruntime.Must(devicesv1alpha1.AddToScheme(s))
	utilruntime.Must(repositoriesv1alpha1.AddToScheme(s))
	utilruntime.Must(workspacesv1alpha1.AddToScheme(s))
	// +kubebuilder:scaffold:scheme
	return s
}

// Supported controller-manager feature flag groups (defined in cmd/rc-manager/options_*.go):
//   - Server:    --metrics-*, --webhook-*, --health-probe-bind-address, --leader-elect, --enable-http2
//   - Runtime:   --runner-image, --windows/darwin-runner-image, --darwin-workspace-root,
//     --lxcfs-dir, --rc-kube-image, --env-tools-image
//   - GPU:       --gpu-resource, --gpu-memory-resource, --gpu-cores-resource
//   - Needy:     --needy-*
//   - DataPlane: --data-plane-gateway-spiffe-id, --data-plane-spiffe-socket-dir, --data-plane-pod-certificate-signer
//   - Docker:    --docker-*
func main() {
	_, _ = memlimit.Set(memlimit.WithProvider(memlimit.FromCgroup))

	var mgrOpts Options

	zapOpts := zap.Options{
		Development: true,
	}

	rootCmd := &cobra.Command{
		Use:           "manager",
		Short:         "Run the rc Kubernetes controller manager",
		Version:       version.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runManager(cmd.Flags(), mgrOpts, zapOpts)
		},
	}
	mgrOpts.AddFlags(rootCmd.Flags())

	zapFlags := flag.NewFlagSet("zap", flag.ContinueOnError)
	zapOpts.BindFlags(zapFlags)
	rootCmd.Flags().AddGoFlagSet(zapFlags)

	rootCmd.AddCommand(gateway.NewCommand(scheme))

	err := rootCmd.Execute()
	if err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

func runManager(flags *pflag.FlagSet, mgrOpts Options, zapOpts zap.Options) error {
	ctrl.SetLogger(zap.New(zap.UseFlagOptions(&zapOpts)))

	shutdownTelemetry, err := telemetry.Init(context.Background(), telemetry.Config{
		ServiceName:    "rc-controller-manager",
		ServiceVersion: version.Version,
	})
	if err != nil {
		setupLog.Error(err, "Failed to initialize OpenTelemetry")
		os.Exit(1)
	}

	flushTelemetry := func() {
		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()

		shutdownErr := shutdownTelemetry(shutdownCtx)
		if shutdownErr != nil {
			setupLog.Error(shutdownErr, "Failed to shut down OpenTelemetry")
		}
	}

	var tlsOpts []func(*tls.Config)
	// if the enable-http2 flag is false (the default), http/2 should be disabled
	// due to its vulnerabilities. More specifically, disabling http/2 will
	// prevent from being vulnerable to the HTTP/2 Stream Cancellation and
	// Rapid Reset CVEs. For more information see:
	// - https://github.com/advisories/GHSA-qppj-fm5r-hxr3
	// - https://github.com/advisories/GHSA-4374-p667-p6c8
	disableHTTP2 := func(c *tls.Config) {
		setupLog.Info("Disabling HTTP/2")

		c.NextProtos = []string{"http/1.1"}
	}

	if !mgrOpts.Server.EnableHTTP2 {
		tlsOpts = append(tlsOpts, disableHTTP2)
	}

	webhookTLSOpts := tlsOpts
	webhookServerOptions := webhook.Options{
		TLSOpts: webhookTLSOpts,
	}

	if len(mgrOpts.Server.WebhookCertPath) > 0 {
		setupLog.Info("Initializing webhook certificate watcher using provided certificates",
			"webhook-cert-path", mgrOpts.Server.WebhookCertPath,
			"webhook-cert-name", mgrOpts.Server.WebhookCertName,
			"webhook-cert-key", mgrOpts.Server.WebhookCertKey)

		webhookServerOptions.CertDir = mgrOpts.Server.WebhookCertPath
		webhookServerOptions.CertName = mgrOpts.Server.WebhookCertName
		webhookServerOptions.KeyName = mgrOpts.Server.WebhookCertKey
	}

	webhookServer := webhook.NewServer(webhookServerOptions)

	metricsServerOptions := metricsserver.Options{
		BindAddress:   mgrOpts.Server.MetricsAddr,
		SecureServing: mgrOpts.Server.SecureMetrics,
		TLSOpts:       tlsOpts,
	}
	if mgrOpts.Server.SecureMetrics {
		metricsServerOptions.FilterProvider = filters.WithAuthenticationAndAuthorization
	}

	if len(mgrOpts.Server.MetricsCertPath) > 0 {
		setupLog.Info("Initializing metrics certificate watcher using provided certificates",
			"metrics-cert-path", mgrOpts.Server.MetricsCertPath,
			"metrics-cert-name", mgrOpts.Server.MetricsCertName,
			"metrics-cert-key", mgrOpts.Server.MetricsCertKey)

		metricsServerOptions.CertDir = mgrOpts.Server.MetricsCertPath
		metricsServerOptions.CertName = mgrOpts.Server.MetricsCertName
		metricsServerOptions.KeyName = mgrOpts.Server.MetricsCertKey
	}

	mgr, err := ctrl.NewManager(ctrl.GetConfigOrDie(), ctrl.Options{
		Scheme:                 scheme,
		Metrics:                metricsServerOptions,
		WebhookServer:          webhookServer,
		HealthProbeBindAddress: mgrOpts.Server.ProbeAddr,
		LeaderElection:         mgrOpts.Server.EnableLeaderElection,
		LeaderElectionID:       "9a17169b.rc.ayaka.io",
	})
	if err != nil {
		setupLog.Error(err, "Failed to start manager")
		os.Exit(1)
	}

	podExecutor, err := processruntime.NewKubernetesPodExecutor(mgr.GetConfig())
	if err != nil {
		setupLog.Error(err, "Failed to create process Pod executor")
		os.Exit(1)
	}

	processRuntime := processruntime.NewKubeRuntime(podExecutor)

	dockerConfig, err := mgrOpts.Docker.Build()
	if err != nil {
		setupLog.Error(err, "Invalid Docker configuration")
		os.Exit(1)
	}

	clientset, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		setupLog.Error(err, "Failed to create Kubernetes clientset")
		os.Exit(1)
	}

	workspaceMetrics, err := metrics.NewWorkspaceMetrics(otel.Meter(metrics.InstrumentationName))
	if err != nil {
		setupLog.Error(err, "Failed to initialize Workspace metrics")
		os.Exit(1)
	}

	workspaceMetricsReg, err := workspacescontroller.RegisterWorkspaceMetricsObserver(mgr.GetClient(), workspaceMetrics)
	if err != nil {
		setupLog.Error(err, "Failed to register Workspace metrics observer")
		os.Exit(1)
	}

	unregisterWorkspaceMetrics := func() {
		unregErr := workspaceMetricsReg.Unregister()
		if unregErr != nil {
			setupLog.Error(unregErr, "Failed to unregister Workspace metrics observer")
		}
	}

	archiveConfig, err := storagearchive.LoadConfigFromEnv()
	if err != nil {
		setupLog.Error(err, "Invalid storage archive configuration")
		os.Exit(1)
	}

	explicitOverlay, err := BuildExplicitOverlay(flags, mgrOpts)
	if err != nil {
		setupLog.Error(err, "Invalid explicit manager configuration")
		os.Exit(1)
	}

	var environment managerconfig.ManagerConfig
	applyExplicitArchiveEnv(archiveConfig, &environment.StorageArchive)
	cfgRuntime, err := initManagerConfig(mgr, mgrOpts.Config, explicitOverlay, managerconfig.WithEnvironment(environment))
	if err != nil {
		setupLog.Error(err, "Failed to initialize manager configuration")
		os.Exit(1)
	}

	effectiveArchiveConfig := archiveConfig.WithManagerConfig(cfgRuntime.store.Current().Config.StorageArchive)

	archiveClient, err := effectiveArchiveConfig.NewClient(context.Background())
	if err != nil {
		setupLog.Error(err, "Unable to initialize storage archive client")
		os.Exit(1)
	}

	registrations := buildControllerRegistrations(controllerRegistrationDeps{
		mgr:            mgr,
		clientset:      clientset,
		mgrOpts:        mgrOpts,
		cfgRuntime:     cfgRuntime,
		dockerConfig:   dockerConfig,
		archiveConfig:  effectiveArchiveConfig,
		archiveClient:  archiveClient,
		wsMetrics:      workspaceMetrics,
		processRuntime: processRuntime,
	})

	err = reconcilex.RegisterAll(mgr, registrations...)
	if err != nil {
		setupLog.Error(err, "Failed to create controller")
		os.Exit(1)
	}
	// +kubebuilder:scaffold:builder

	err = mgr.AddHealthzCheck("healthz", healthz.Ping)
	if err != nil {
		setupLog.Error(err, "Failed to set up health check")
		os.Exit(1)
	}

	err = mgr.AddReadyzCheck("readyz", healthz.Ping)
	if err != nil {
		setupLog.Error(err, "Failed to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("Starting manager",
		"version", version.Version,
		"rcKubeImage", mgrOpts.Runtime.RCKubeImage,
		"envToolsImage", mgrOpts.Runtime.EnvToolsImage)

	err = mgr.Start(ctrl.SetupSignalHandler())
	if err != nil {
		setupLog.Error(err, "Failed to run manager")
		unregisterWorkspaceMetrics()
		flushTelemetry()
		os.Exit(1)
	}

	unregisterWorkspaceMetrics()
	flushTelemetry()

	return nil
}

type controllerRegistrationDeps struct {
	mgr            ctrl.Manager
	clientset      kubernetes.Interface
	mgrOpts        Options
	cfgRuntime     managerConfigRuntime
	dockerConfig   workspacescontroller.DockerConfig
	archiveConfig  storagearchive.Config
	archiveClient  storagearchive.Client
	wsMetrics      *metrics.WorkspaceMetrics
	processRuntime *processruntime.KubeRuntime
}

func buildControllerRegistrations(deps controllerRegistrationDeps) []reconcilex.Registration {
	mgr := deps.mgr
	mgrOpts := deps.mgrOpts
	cfgRuntime := deps.cfgRuntime

	var needyImage string
	if cfgRuntime.store != nil {
		needyImage = cfgRuntime.store.Current().Config.Needy.Image
	}

	return []reconcilex.Registration{
		{
			Name: "agentcredential",
			Setup: (&configscontroller.AgentCredentialReconciler{
				Client: mgr.GetClient(),
				Scheme: mgr.GetScheme(),
			}).SetupWithManager,
		},
		{
			Name: "credential",
			Setup: (&configscontroller.CredentialReconciler{
				Client: mgr.GetClient(),
				Scheme: mgr.GetScheme(),
			}).SetupWithManager,
		},
		{
			Name: "repositories-repository",
			Setup: (&repositoriescontroller.RepositoryReconciler{
				Client:      mgr.GetClient(),
				Scheme:      mgr.GetScheme(),
				RunnerImage: mgrOpts.Runtime.RunnerImage,
			}).SetupWithManager,
		},
		{
			Name: "repositories-repositoryexec",
			Setup: (&repositoriescontroller.RepositoryExecReconciler{
				Client:      mgr.GetClient(),
				Scheme:      mgr.GetScheme(),
				RunnerImage: mgrOpts.Runtime.RunnerImage,
			}).SetupWithManager,
		},
		{
			Name: "repositories-worktree",
			Setup: (&repositoriescontroller.WorktreeReconciler{
				Client:      mgr.GetClient(),
				Scheme:      mgr.GetScheme(),
				RunnerImage: mgrOpts.Runtime.RunnerImage,
			}).SetupWithManager,
		},
		{
			Name: "workspaces-workspaceenvironment",
			Setup: (&workspacescontroller.WorkspaceEnvironmentReconciler{
				Client:             mgr.GetClient(),
				APIReader:          mgr.GetAPIReader(),
				Scheme:             mgr.GetScheme(),
				RCKubeImage:        mgrOpts.Runtime.RCKubeImage,
				EnvToolsImage:      mgrOpts.Runtime.EnvToolsImage,
				RunnerImage:        mgrOpts.Runtime.RunnerImage,
				WindowsRunnerImage: mgrOpts.Runtime.WindowsRunnerImage,
				PodLogs:            workspacescontroller.NewPodLogReader(deps.clientset),
				Config:             cfgRuntime.store,
			}).SetupWithManager,
		},
		{
			Name: "workspaces-workspace",
			Setup: (&workspacescontroller.WorkspaceReconciler{
				Client:                        mgr.GetClient(),
				Scheme:                        mgr.GetScheme(),
				RunnerImage:                   mgrOpts.Runtime.RunnerImage,
				WindowsRunnerImage:            mgrOpts.Runtime.WindowsRunnerImage,
				DarwinRunnerImage:             mgrOpts.Runtime.DarwinRunnerImage,
				DarwinWorkspaceRoot:           mgrOpts.Runtime.DarwinWorkspaceRoot,
				LXCFSDir:                      mgrOpts.Runtime.LXCFSDir,
				PodLevelResources:             mgrOpts.Runtime.PodLevelResources,
				RCKubeImage:                   mgrOpts.Runtime.RCKubeImage,
				EnvToolsImage:                 mgrOpts.Runtime.EnvToolsImage,
				NeedyImage:                    needyImage,
				DataPlaneGatewaySPIFFEID:      mgrOpts.DataPlane.GatewaySPIFFEID,
				DataPlaneSPIFFESocketDir:      mgrOpts.DataPlane.SPIFFESocketDir,
				DataPlanePodCertificateSigner: mgrOpts.DataPlane.PodCertificateSigner,
				Docker:                        deps.dockerConfig,
				StorageArchive:                deps.archiveConfig,
				StorageArchiveClient:          deps.archiveClient,
				GPUResources:                  mgrOpts.GPU.Build(),
				Metrics:                       deps.wsMetrics,
				Config:                        cfgRuntime.store,
				RolloutMetrics:                cfgRuntime.rolloutMetrics,
				ConfigReloadEvents:            cfgRuntime.reloadEvents,
			}).SetupWithManager,
		},
		{
			Name: "workspaces-warmpool",
			Setup: (&workspacescontroller.WorkspaceWarmPoolReconciler{
				Client:             mgr.GetClient(),
				Scheme:             mgr.GetScheme(),
				RunnerImage:        mgrOpts.Runtime.RunnerImage,
				LXCFSDir:           mgrOpts.Runtime.LXCFSDir,
				PodLevelResources:  mgrOpts.Runtime.PodLevelResources,
				RCKubeImage:        mgrOpts.Runtime.RCKubeImage,
				Docker:             deps.dockerConfig,
				Config:             cfgRuntime.store,
				RolloutMetrics:     cfgRuntime.rolloutMetrics,
				ConfigReloadEvents: cfgRuntime.warmPoolReloadEvents,
			}).SetupWithManager,
		},
		{
			Name: "devices-devicedefinition",
			Setup: (&devicescontroller.DeviceDefinitionReconciler{
				Client:   mgr.GetClient(),
				Scheme:   mgr.GetScheme(),
				Recorder: mgr.GetEventRecorder("devices-devicedefinition"),
			}).SetupWithManager,
		},
		{
			Name: "devices-device",
			Setup: (&devicescontroller.DeviceReconciler{
				Client:      mgr.GetClient(),
				APIReader:   mgr.GetAPIReader(),
				Scheme:      mgr.GetScheme(),
				Recorder:    mgr.GetEventRecorder("devices-device"),
				Config:      cfgRuntime.store,
				RCKubeImage: mgrOpts.Runtime.RCKubeImage,
			}).SetupWithManager,
		},
		{
			Name: "devices-warmpool",
			Setup: (&devicescontroller.DeviceWarmPoolReconciler{
				Client:      mgr.GetClient(),
				APIReader:   mgr.GetAPIReader(),
				Scheme:      mgr.GetScheme(),
				Recorder:    mgr.GetEventRecorder("devices-warmpool"),
				Config:      cfgRuntime.store,
				RCKubeImage: mgrOpts.Runtime.RCKubeImage,
			}).SetupWithManager,
		},
		{
			Name: "workspaces-workspace-retention",
			Setup: (&workspacescontroller.WorkspaceRetentionReconciler{
				Client:   mgr.GetClient(),
				History:  deps.processRuntime,
				Activity: deps.processRuntime,
				Config:   cfgRuntime.store,
			}).SetupWithManager,
		},
		{
			Name: "workspaces-environment-retention",
			Setup: (&workspacescontroller.WorkspaceEnvironmentRetentionReconciler{
				Client:  mgr.GetClient(),
				History: deps.processRuntime,
			}).SetupWithManager,
		},
		{
			Name: "workspaces-workspaceexec",
			Setup: (&workspacescontroller.WorkspaceExecReconciler{
				Client:      mgr.GetClient(),
				Scheme:      mgr.GetScheme(),
				Runtime:     deps.processRuntime,
				RCKubeImage: mgrOpts.Runtime.RCKubeImage,
				Config:      cfgRuntime.store,
			}).SetupWithManager,
		},
		{
			Name: "repositories-worktreeexec",
			Setup: (&repositoriescontroller.WorktreeExecReconciler{
				Client:      mgr.GetClient(),
				Scheme:      mgr.GetScheme(),
				RunnerImage: mgrOpts.Runtime.RunnerImage,
			}).SetupWithManager,
		},
		{
			Name: "repositories-repositorysync",
			Setup: (&repositoriescontroller.RepositorySyncReconciler{
				RunnerImage: mgrOpts.Runtime.RunnerImage,
				Client:      mgr.GetClient(),
				Scheme:      mgr.GetScheme(),
			}).SetupWithManager,
		},
		{
			Name: "workspaces-actor",
			Setup: needycontroller.NewActorReconciler(
				mgr.GetClient(),
				mgr.GetScheme(),
				needycontroller.Config{},
				needycontroller.WithActorManagerConfig(cfgRuntime.store),
			).SetupWithManager,
		},
		{
			Name: "workspaces-needy",
			Setup: needycontroller.NewReconciler(
				mgr.GetClient(),
				mgr.GetScheme(),
				needycontroller.Config{},
				needycontroller.WithManagerConfig(cfgRuntime.store),
			).SetupWithManager,
		},
		reconcilex.RegisterIf(cfgRuntime.watchConfigMap, "rc-manager-config", (&managerconfig.ConfigMapReconciler{
			Client:    mgr.GetClient(),
			Namespace: cfgRuntime.namespace,
			Name:      mgrOpts.Config.ConfigMapName,
			Key:       mgrOpts.Config.ConfigMapKey,
			Store:     cfgRuntime.store,
			Metrics:   cfgRuntime.reloadMetrics,
		}).SetupWithManager),
	}
}

type managerConfigRuntime struct {
	store                *managerconfig.Store
	reloadMetrics        *managerconfig.ReloadMetrics
	rolloutMetrics       *managerconfig.RolloutMetrics
	reloadEvents         chan event.GenericEvent
	warmPoolReloadEvents chan event.GenericEvent
	watchConfigMap       bool
	namespace            string
}

func initManagerConfig(
	mgr ctrl.Manager,
	cfgOpts ConfigOptions,
	explicitOverlay managerconfig.ManagerConfig,
	opts ...managerconfig.Option,
) (managerConfigRuntime, error) {
	podNamespace := os.Getenv("POD_NAMESPACE")

	var (
		initialConfigYAML []byte
		initialConfigRV   string
	)

	watchConfigMap := cfgOpts.ConfigMapName != "" && podNamespace != ""
	if watchConfigMap {
		configMap := new(corev1.ConfigMap)

		getErr := mgr.GetAPIReader().Get(context.Background(), types.NamespacedName{
			Namespace: podNamespace,
			Name:      cfgOpts.ConfigMapName,
		}, configMap)
		switch {
		case getErr == nil:
			initialConfigYAML = managerconfig.ExtractConfigYAML(configMap, cfgOpts.ConfigMapKey)
			initialConfigRV = configMap.ResourceVersion
		case apierrors.IsNotFound(getErr) && !cfgOpts.ConfigMapRequired:
			setupLog.Info("Manager ConfigMap not found at startup; using defaults and CLI/env overrides until created",
				"namespace", podNamespace, "name", cfgOpts.ConfigMapName)
		default:
			return managerConfigRuntime{}, fmt.Errorf("load startup manager ConfigMap %s/%s: %w", podNamespace, cfgOpts.ConfigMapName, getErr)
		}
	}

	configStore, err := managerconfig.NewStore(explicitOverlay, initialConfigYAML, initialConfigRV, opts...)
	if err != nil {
		return managerConfigRuntime{}, fmt.Errorf("build manager config store: %w", err)
	}

	reloadMetrics, err := managerconfig.NewReloadMetrics(otel.Meter(metrics.InstrumentationName))
	if err != nil {
		return managerConfigRuntime{}, fmt.Errorf("initialize config reload metrics: %w", err)
	}

	rolloutMetrics, err := managerconfig.NewRolloutMetrics(otel.Meter(metrics.InstrumentationName))
	if err != nil {
		return managerConfigRuntime{}, fmt.Errorf("initialize rollout metrics: %w", err)
	}

	configReloadEvents := make(chan event.GenericEvent, 256)
	warmPoolReloadEvents := make(chan event.GenericEvent, 256)

	configStore.SetOnUpdate(func(prev, next *managerconfig.Snapshot) {
		if prev.RuntimeConfigHash == next.RuntimeConfigHash && prev.RolloutsHash == next.RolloutsHash {
			return
		}

		listCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		var wsList workspacesv1alpha1.WorkspaceList

		listErr := mgr.GetClient().List(listCtx, &wsList)
		if listErr != nil {
			setupLog.Error(listErr, "Failed to list Workspaces after manager config reload")
		} else {
			for i := range wsList.Items {
				ws := &wsList.Items[i]
				if ws.Spec.DesiredState != workspacesv1alpha1.WorkspaceDesiredStateRunning {
					continue
				}

				select {
				case configReloadEvents <- event.GenericEvent{Object: ws}:
				default:
					setupLog.Info("Config reload event buffer full; skipping immediate enqueue", "workspace", ws.Namespace+"/"+ws.Name)
				}
			}
		}

		var poolList workspacesv1alpha1.WorkspaceWarmPoolList

		poolListErr := mgr.GetClient().List(listCtx, &poolList)
		if poolListErr != nil {
			setupLog.Error(poolListErr, "Failed to list WorkspaceWarmPools after manager config reload")
			return
		}

		for i := range poolList.Items {
			pool := &poolList.Items[i]

			select {
			case warmPoolReloadEvents <- event.GenericEvent{Object: pool}:
			default:
				setupLog.Info("Config reload event buffer full; skipping immediate enqueue", "warmPool", pool.Namespace+"/"+pool.Name)
			}
		}
	})

	return managerConfigRuntime{
		store:                configStore,
		reloadMetrics:        reloadMetrics,
		rolloutMetrics:       rolloutMetrics,
		reloadEvents:         configReloadEvents,
		warmPoolReloadEvents: warmPoolReloadEvents,
		watchConfigMap:       watchConfigMap,
		namespace:            podNamespace,
	}, nil
}
