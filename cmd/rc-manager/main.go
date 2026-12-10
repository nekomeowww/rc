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
	"go.opentelemetry.io/otel"
	"k8s.io/client-go/kubernetes"
	_ "k8s.io/client-go/plugin/pkg/client/auth"

	"k8s.io/apimachinery/pkg/runtime"
	utilruntime "k8s.io/apimachinery/pkg/util/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/healthz"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	"sigs.k8s.io/controller-runtime/pkg/metrics/filters"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"
	"sigs.k8s.io/controller-runtime/pkg/webhook"

	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/configs/v1alpha1"
	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	configscontroller "github.com/nekomeowww/rc/internal/controllers/configs"
	needycontroller "github.com/nekomeowww/rc/internal/controllers/needy"
	repositoriescontroller "github.com/nekomeowww/rc/internal/controllers/repositories"
	workspacescontroller "github.com/nekomeowww/rc/internal/controllers/workspaces"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/metrics"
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
//   - DataPlane: --data-plane-gateway-spiffe-id, --data-plane-spiffe-socket-dir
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
		RunE: func(_ *cobra.Command, _ []string) error {
			return runManager(mgrOpts, zapOpts)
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

func runManager(mgrOpts Options, zapOpts zap.Options) error {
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

	needyConfig, err := mgrOpts.Needy.Build()
	if err != nil {
		setupLog.Error(err, "Invalid needy configuration")
		os.Exit(1)
	}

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

	archiveConfig := workspacescontroller.StorageArchiveConfigFromEnv()

	var archiveClient workspacescontroller.StorageArchiveClient
	if archiveConfig.AccessRoleARN != "" {
		archiveClient, err = workspacescontroller.NewAWSStorageArchiveClient(context.Background(), archiveConfig.DefaultRegion, archiveConfig.AccessRoleARN)
		if err != nil {
			setupLog.Error(err, "Unable to initialize AWS storage archive client")
			os.Exit(1)
		}
	} else if archiveConfig.StaticAccessKeyID != "" && archiveConfig.StaticSecretAccessKey != "" {
		archiveClient, err = workspacescontroller.NewStaticStorageArchiveClient(
			context.Background(),
			archiveConfig.DefaultRegion,
			archiveConfig.Endpoint,
			archiveConfig.StaticAccessKeyID,
			archiveConfig.StaticSecretAccessKey,
		)
		if err != nil {
			setupLog.Error(err, "Unable to initialize static S3 storage archive client")
			os.Exit(1)
		}
	}

	err = reconcilex.RegisterAll(
		mgr,
		reconcilex.Registration{
			Name: "agentcredential",
			Setup: (&configscontroller.AgentCredentialReconciler{
				Client: mgr.GetClient(),
				Scheme: mgr.GetScheme(),
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "credential",
			Setup: (&configscontroller.CredentialReconciler{
				Client: mgr.GetClient(),
				Scheme: mgr.GetScheme(),
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "repositories-repository",
			Setup: (&repositoriescontroller.RepositoryReconciler{
				Client:      mgr.GetClient(),
				Scheme:      mgr.GetScheme(),
				RunnerImage: mgrOpts.Runtime.RunnerImage,
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "repositories-repositoryexec",
			Setup: (&repositoriescontroller.RepositoryExecReconciler{
				Client:      mgr.GetClient(),
				Scheme:      mgr.GetScheme(),
				RunnerImage: mgrOpts.Runtime.RunnerImage,
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "repositories-worktree",
			Setup: (&repositoriescontroller.WorktreeReconciler{
				Client:      mgr.GetClient(),
				Scheme:      mgr.GetScheme(),
				RunnerImage: mgrOpts.Runtime.RunnerImage,
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "workspaces-workspaceenvironment",
			Setup: (&workspacescontroller.WorkspaceEnvironmentReconciler{
				Client:             mgr.GetClient(),
				APIReader:          mgr.GetAPIReader(),
				Scheme:             mgr.GetScheme(),
				RCKubeImage:        mgrOpts.Runtime.RCKubeImage,
				EnvToolsImage:      mgrOpts.Runtime.EnvToolsImage,
				RunnerImage:        mgrOpts.Runtime.RunnerImage,
				WindowsRunnerImage: mgrOpts.Runtime.WindowsRunnerImage,
				PodLogs:            workspacescontroller.NewPodLogReader(clientset),
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "workspaces-workspace",
			Setup: (&workspacescontroller.WorkspaceReconciler{
				Client:                   mgr.GetClient(),
				Scheme:                   mgr.GetScheme(),
				RunnerImage:              mgrOpts.Runtime.RunnerImage,
				WindowsRunnerImage:       mgrOpts.Runtime.WindowsRunnerImage,
				DarwinRunnerImage:        mgrOpts.Runtime.DarwinRunnerImage,
				DarwinWorkspaceRoot:      mgrOpts.Runtime.DarwinWorkspaceRoot,
				LXCFSDir:                 mgrOpts.Runtime.LXCFSDir,
				RCKubeImage:              mgrOpts.Runtime.RCKubeImage,
				EnvToolsImage:            mgrOpts.Runtime.EnvToolsImage,
				NeedyImage:               needyConfig.Image,
				DataPlaneGatewaySPIFFEID: mgrOpts.DataPlane.GatewaySPIFFEID,
				DataPlaneSPIFFESocketDir: mgrOpts.DataPlane.SPIFFESocketDir,
				Docker:                   dockerConfig,
				StorageArchive:           archiveConfig,
				StorageArchiveClient:     archiveClient,
				GPUResources:             mgrOpts.GPU.Build(),
				Metrics:                  workspaceMetrics,
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "workspaces-workspace-retention",
			Setup: (&workspacescontroller.WorkspaceRetentionReconciler{
				Client:   mgr.GetClient(),
				History:  processRuntime,
				Activity: processRuntime,
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "workspaces-environment-retention",
			Setup: (&workspacescontroller.WorkspaceEnvironmentRetentionReconciler{
				Client:  mgr.GetClient(),
				History: processRuntime,
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "workspaces-workspaceexec",
			Setup: (&workspacescontroller.WorkspaceExecReconciler{
				Client:      mgr.GetClient(),
				Scheme:      mgr.GetScheme(),
				Runtime:     processRuntime,
				RCKubeImage: mgrOpts.Runtime.RCKubeImage,
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "repositories-worktreeexec",
			Setup: (&repositoriescontroller.WorktreeExecReconciler{
				Client:      mgr.GetClient(),
				Scheme:      mgr.GetScheme(),
				RunnerImage: mgrOpts.Runtime.RunnerImage,
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "repositories-repositorysync",
			Setup: (&repositoriescontroller.RepositorySyncReconciler{
				RunnerImage: mgrOpts.Runtime.RunnerImage,
				Client:      mgr.GetClient(),
				Scheme:      mgr.GetScheme(),
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "workspaces-actor",
			Setup: (&needycontroller.ActorReconciler{
				Client: mgr.GetClient(),
				Scheme: mgr.GetScheme(),
				Config: needyConfig,
			}).SetupWithManager,
		},
		reconcilex.Registration{
			Name: "workspaces-needy",
			Setup: (&needycontroller.Reconciler{
				Client: mgr.GetClient(),
				Scheme: mgr.GetScheme(),
				Config: needyConfig,
			}).SetupWithManager,
		},
	)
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
