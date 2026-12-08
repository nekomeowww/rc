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

	repositoriesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/repositories/v1alpha1"
	configsv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/v1alpha1"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
	managerflags "github.com/nekomeowww/rc/internal/cli/manager"
	"github.com/nekomeowww/rc/internal/controller"
	repositoriescontroller "github.com/nekomeowww/rc/internal/controller/repositories"
	workspacescontroller "github.com/nekomeowww/rc/internal/controller/workspaces"
	"github.com/nekomeowww/rc/internal/datad/gateway"
	processruntime "github.com/nekomeowww/rc/internal/execution"
	"github.com/nekomeowww/rc/internal/version"
	"github.com/nekomeowww/rc/pkg/metrics"
	"github.com/nekomeowww/rc/pkg/telemetry"
	// +kubebuilder:scaffold:imports
)

var (
	scheme   = runtime.NewScheme()
	setupLog = ctrl.Log.WithName("setup")
)

func init() {
	utilruntime.Must(clientgoscheme.AddToScheme(scheme))

	utilruntime.Must(configsv1alpha1.AddToScheme(scheme))
	utilruntime.Must(repositoriesv1alpha1.AddToScheme(scheme))
	utilruntime.Must(workspacesv1alpha1.AddToScheme(scheme))
	// +kubebuilder:scaffold:scheme
}

// Supported controller-manager feature flag groups (defined in internal/cli/manager/options_*.go):
//   - Server:    --metrics-*, --webhook-*, --health-probe-bind-address, --leader-elect, --enable-http2
//   - Runtime:   --runner-image, --windows/darwin-runner-image, --darwin-workspace-root,
//     --lxcfs-dir, --rc-kube-image, --env-tools-image
//   - GPU:       --gpu-resource, --gpu-memory-resource, --gpu-cores-resource
//   - Needy:     --needy-*
//   - DataPlane: --data-plane-gateway-spiffe-id, --data-plane-spiffe-socket-dir
//   - Docker:    --docker-*
func main() {
	var mgrOpts managerflags.Options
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

	rootCmd.AddCommand(&cobra.Command{
		Use:                "data-plane-gateway",
		Short:              "Run the Workspace Data Plane Gateway",
		DisableFlagParsing: true,
		SilenceUsage:       true,
		SilenceErrors:      true,
		RunE: func(_ *cobra.Command, args []string) error {
			if err := gateway.Run(args, scheme); err != nil {
				return fmt.Errorf("data-plane-gateway: %w", err)
			}
			return nil
		},
	})

	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintf(os.Stderr, "%v\n", err)
		os.Exit(1)
	}
}

// nolint:gocyclo
func runManager(mgrOpts managerflags.Options, zapOpts zap.Options) error {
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
		if shutdownErr := shutdownTelemetry(shutdownCtx); shutdownErr != nil {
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

	if err := (&controller.AgentCredentialReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "agentcredential")
		os.Exit(1)
	}
	if err := (&controller.CredentialReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "credential")
		os.Exit(1)
	}
	if err := (&repositoriescontroller.RepositoryReconciler{
		Client:      mgr.GetClient(),
		Scheme:      mgr.GetScheme(),
		RunnerImage: mgrOpts.Runtime.RunnerImage,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "repositories-repository")
		os.Exit(1)
	}
	if err := (&repositoriescontroller.RepositoryExecReconciler{
		Client:      mgr.GetClient(),
		Scheme:      mgr.GetScheme(),
		RunnerImage: mgrOpts.Runtime.RunnerImage,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "repositories-repositoryexec")
		os.Exit(1)
	}
	if err := (&repositoriescontroller.WorktreeReconciler{
		Client:      mgr.GetClient(),
		Scheme:      mgr.GetScheme(),
		RunnerImage: mgrOpts.Runtime.RunnerImage,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "repositories-worktree")
		os.Exit(1)
	}
	clientset, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		setupLog.Error(err, "Failed to create Kubernetes clientset")
		os.Exit(1)
	}
	if err := (&workspacescontroller.WorkspaceEnvironmentReconciler{
		Client:             mgr.GetClient(),
		APIReader:          mgr.GetAPIReader(),
		Scheme:             mgr.GetScheme(),
		RCKubeImage:        mgrOpts.Runtime.RCKubeImage,
		EnvToolsImage:      mgrOpts.Runtime.EnvToolsImage,
		RunnerImage:        mgrOpts.Runtime.RunnerImage,
		WindowsRunnerImage: mgrOpts.Runtime.WindowsRunnerImage,
		PodLogs:            workspacescontroller.NewPodLogReader(clientset),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "workspaces-workspaceenvironment")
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
	defer func() {
		if unregErr := workspaceMetricsReg.Unregister(); unregErr != nil {
			setupLog.Error(unregErr, "Failed to unregister Workspace metrics observer")
		}
	}()
	if err := (&workspacescontroller.WorkspaceReconciler{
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
		GPUResources:             mgrOpts.GPU.Build(),
		Metrics:                  workspaceMetrics,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "workspaces-workspace")
		os.Exit(1)
	}
	if err := (&workspacescontroller.WorkspaceRetentionReconciler{
		Client:   mgr.GetClient(),
		History:  processRuntime,
		Activity: processRuntime,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "workspaces-workspace-retention")
		os.Exit(1)
	}
	if err := (&workspacescontroller.WorkspaceEnvironmentRetentionReconciler{
		Client:  mgr.GetClient(),
		History: processRuntime,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "workspaces-environment-retention")
		os.Exit(1)
	}
	if err := (&workspacescontroller.WorkspaceExecReconciler{
		Client:      mgr.GetClient(),
		Scheme:      mgr.GetScheme(),
		Runtime:     processRuntime,
		RCKubeImage: mgrOpts.Runtime.RCKubeImage,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "workspaces-workspaceexec")
		os.Exit(1)
	}
	if err := (&repositoriescontroller.WorktreeExecReconciler{
		Client:      mgr.GetClient(),
		Scheme:      mgr.GetScheme(),
		RunnerImage: mgrOpts.Runtime.RunnerImage,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "repositories-worktreeexec")
		os.Exit(1)
	}
	if err := (&repositoriescontroller.RepositorySyncReconciler{
		RunnerImage: mgrOpts.Runtime.RunnerImage,
		Client:      mgr.GetClient(),
		Scheme:      mgr.GetScheme(),
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "repositories-repositorysync")
		os.Exit(1)
	}
	if err := (&workspacescontroller.ActorReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Config: needyConfig,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "workspaces-actor")
		os.Exit(1)
	}
	if err := (&workspacescontroller.NeedyReconciler{
		Client: mgr.GetClient(),
		Scheme: mgr.GetScheme(),
		Config: needyConfig,
	}).SetupWithManager(mgr); err != nil {
		setupLog.Error(err, "Failed to create controller", "controller", "workspaces-needy")
		os.Exit(1)
	}
	// +kubebuilder:scaffold:builder

	if err := mgr.AddHealthzCheck("healthz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up health check")
		os.Exit(1)
	}
	if err := mgr.AddReadyzCheck("readyz", healthz.Ping); err != nil {
		setupLog.Error(err, "Failed to set up ready check")
		os.Exit(1)
	}

	setupLog.Info("Starting manager",
		"version", version.Version,
		"rcKubeImage", mgrOpts.Runtime.RCKubeImage,
		"envToolsImage", mgrOpts.Runtime.EnvToolsImage)
	if err := mgr.Start(ctrl.SetupSignalHandler()); err != nil {
		setupLog.Error(err, "Failed to run manager")
		flushTelemetry()
		os.Exit(1)
	}
	flushTelemetry()

	return nil
}
