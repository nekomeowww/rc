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
	"fmt"
	"os"

	"github.com/spf13/pflag"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacescontroller "github.com/nekomeowww/rc/internal/controllers/workspaces"
	"github.com/nekomeowww/rc/internal/managerconfig"
)

// ConfigOptions configures the in-cluster ConfigMap watched for hot-reloaded
// cluster-level manager configuration.
type ConfigOptions struct {
	ConfigMapName     string
	ConfigMapKey      string
	ConfigMapRequired bool
}

// AddFlags binds the ConfigMap hot-reload flags onto fs.
func (o *ConfigOptions) AddFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.ConfigMapName, "configmap-name", managerconfig.DefaultConfigMapName,
		"Name of the ConfigMap in POD_NAMESPACE watched for hot-reloaded manager configuration. Empty disables ConfigMap loading.")
	fs.StringVar(&o.ConfigMapKey, "configmap-key", managerconfig.DefaultConfigMapKey,
		"Data key inside the manager ConfigMap containing YAML configuration.")
	fs.BoolVar(&o.ConfigMapRequired, "configmap-required", false,
		"Fail fast at startup if the configured manager ConfigMap does not exist.")
}

// BuildExplicitOverlay extracts only explicitly set CLI flags (via fs.Visit)
// and explicitly set RC_ARCHIVE_* environment variables so precedence stays
// strictly: defaults < ConfigMap < explicit CLI flags / legacy env vars.
func BuildExplicitOverlay(
	fs *pflag.FlagSet,
	opts Options,
	archiveEnv workspacescontroller.StorageArchiveConfig,
) (managerconfig.ManagerConfig, error) {
	explicit := map[string]bool{}

	fs.Visit(func(f *pflag.Flag) {
		explicit[f.Name] = true
	})

	var overlay managerconfig.ManagerConfig

	applyExplicitRuntime(explicit, opts.Runtime, &overlay.Runtime)
	applyExplicitGPU(explicit, opts.GPU, &overlay.GPU)
	applyExplicitDataPlane(explicit, opts.DataPlane, &overlay.DataPlane)

	err := applyExplicitDocker(explicit, opts.Docker, &overlay.Docker)
	if err != nil {
		return managerconfig.ManagerConfig{}, err
	}

	err = applyExplicitNeedy(explicit, opts.Needy, &overlay.Needy)
	if err != nil {
		return managerconfig.ManagerConfig{}, err
	}

	applyExplicitArchiveEnv(archiveEnv, &overlay.StorageArchive)

	return overlay, nil
}

func applyExplicitRuntime(explicit map[string]bool, opts RuntimeOptions, dst *managerconfig.RuntimeConfig) {
	if explicit["runner-image"] {
		dst.RunnerImage = opts.RunnerImage
	}

	if explicit["windows-runner-image"] {
		dst.WindowsRunnerImage = opts.WindowsRunnerImage
	}

	if explicit["darwin-runner-image"] {
		dst.DarwinRunnerImage = opts.DarwinRunnerImage
	}

	if explicit["darwin-workspace-root"] {
		dst.DarwinWorkspaceRoot = opts.DarwinWorkspaceRoot
	}

	if explicit["lxcfs-dir"] {
		dst.LXCFSDir = opts.LXCFSDir
	}

	if explicit["rc-kube-image"] {
		dst.RCKubeImage = opts.RCKubeImage
	}

	if explicit["env-tools-image"] {
		dst.EnvToolsImage = opts.EnvToolsImage
	}

	if explicit["enable-pod-level-resources"] {
		enabled := opts.PodLevelResources
		dst.PodLevelResources = &enabled
	}
}

func applyExplicitGPU(explicit map[string]bool, opts GPUOptions, dst *managerconfig.GPUConfig) {
	if explicit["gpu-resource"] {
		dst.Resource = opts.Resource
	}

	if explicit["gpu-memory-resource"] {
		dst.MemoryResource = opts.MemoryResource
	}

	if explicit["gpu-cores-resource"] {
		dst.CoresResource = opts.CoresResource
	}
}

func applyExplicitDataPlane(explicit map[string]bool, opts DataPlaneOptions, dst *managerconfig.DataPlaneConfig) {
	if explicit["data-plane-gateway-spiffe-id"] {
		dst.GatewaySPIFFEID = opts.GatewaySPIFFEID
	}

	if explicit["data-plane-spiffe-socket-dir"] {
		dst.SPIFFESocketDir = opts.SPIFFESocketDir
	}

	if explicit["data-plane-pod-certificate-signer"] {
		dst.PodCertificateSigner = opts.PodCertificateSigner
	}
}

func applyExplicitDocker(explicit map[string]bool, opts DockerOptions, dst *managerconfig.DockerConfig) error {
	built, err := opts.Build()
	if err != nil {
		return fmt.Errorf("build explicit Docker flags: %w", err)
	}

	if explicit["docker-runtime-class"] {
		dst.RuntimeClass = built.RuntimeClass
	}

	if explicit["docker-allow-unsafe-default-runtime"] {
		dst.AllowUnsafeDefaultRuntime = new(built.AllowUnsafeDefaultRuntime)
	}

	if explicit["docker-dind-image"] {
		dst.DinDImage = built.DinDImage
	}

	if explicit["docker-node-selector"] {
		dst.NodeSelector = built.NodeSelector
	}

	if explicit["docker-tolerations"] {
		dst.Tolerations = built.Tolerations
	}

	if explicit["docker-storage-class"] {
		dst.StorageClass = built.StorageClass
	}

	if explicit["docker-storage-volume-mode"] {
		dst.StorageVolumeMode = built.StorageVolumeMode
	}

	if explicit["docker-default-storage"] {
		dst.DefaultStorage = new(built.DefaultStorage.DeepCopy())
	}

	if explicit["docker-registry-mirror"] {
		dst.RegistryMirror = built.RegistryMirror
	}

	if explicit["docker-lazy"] {
		dst.Lazy = new(built.Lazy)
	}

	return nil
}

func applyExplicitNeedy(explicit map[string]bool, opts NeedyOptions, dst *managerconfig.NeedyConfig) error {
	built, err := opts.parse()
	if err != nil {
		return fmt.Errorf("build explicit Needy flags: %w", err)
	}

	if explicit["needy-kvm-group"] {
		dst.KVMGroup = new(built.KVMGroup)
	}
	// This local identity defaults to POD_NAMESPACE even without an explicit flag.
	dst.ControllerNamespace = built.ControllerNamespace
	if explicit["needy-image"] {
		dst.Image = built.Image
	}

	if explicit["needy-kvm-resource"] {
		dst.KVMResource = string(built.KVMResource)
	}

	if explicit["needy-kvm-node-selector"] {
		dst.KVMNodeSelector = built.KVMNodeSelector
	}

	if explicit["needy-kvm-tolerations"] {
		dst.KVMTolerations = built.KVMTolerations
	}

	if explicit["needy-daemon-kvm"] {
		dst.DaemonKVM = new(built.DaemonKVM)
	}

	if explicit["needy-daemon-storage-class"] {
		dst.DaemonStorageClass = built.DaemonStorageClass
	}

	if explicit["needy-gateway-block-cidrs"] {
		dst.GatewayBlockCIDRs = built.GatewayBlockCIDRs
	}

	if explicit["needy-network-policies"] {
		dst.NetworkPolicies = new(built.NetworkPolicies)
	}

	return nil
}

func applyExplicitArchiveEnv(envCfg workspacescontroller.StorageArchiveConfig, dst *managerconfig.StorageArchiveConfig) {
	if _, ok := os.LookupEnv("RC_ARCHIVE_CLUSTER_NAME"); ok {
		dst.ClusterName = envCfg.ClusterName
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_S3_BUCKET"); ok {
		dst.Bucket = envCfg.DefaultBucket
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_AWS_REGION"); ok {
		dst.Region = envCfg.DefaultRegion
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_S3_ENDPOINT"); ok {
		dst.Endpoint = envCfg.Endpoint
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_S3_DISABLE_TLS"); ok {
		dst.DisableTLS = new(envCfg.DisableTLS)
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_ACCESS_ROLE_ARN"); ok {
		dst.AccessRoleARN = envCfg.AccessRoleARN
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_AFTER_SUSPENDED"); ok {
		dst.AfterSuspended = &metav1.Duration{Duration: envCfg.DefaultAfterSuspended}
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_SESSION_DURATION"); ok {
		dst.SessionDuration = &metav1.Duration{Duration: envCfg.SessionDuration}
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_KOPIA_IMAGE"); ok {
		ensureKopiaConfig(dst).Image = envCfg.KopiaImage
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_BLOCK_ARCHIVE_IMAGE"); ok {
		dst.BlockArchiveImage = envCfg.BlockArchiveImage
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_HOLD_IMAGE"); ok {
		dst.HoldImage = envCfg.HoldImage
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_FORMAT"); ok {
		dst.Format = envCfg.Format
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_RESTORE_PARALLEL"); ok {
		dst.RestoreParallel = new(envCfg.RestoreParallel)
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_RESTORE_MODE"); ok {
		dst.RestoreMode = envCfg.RestoreMode
	}

	if res := kopiaEnvResourceRequirements(envCfg); res != nil {
		ensureKopiaConfig(dst).Resources = res
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB"); ok {
		ensureKopiaConfig(dst).ContentCacheMB = new(envCfg.KopiaContentCacheMB)
	}

	if _, ok := os.LookupEnv("RC_ARCHIVE_KOPIA_METADATA_CACHE_MB"); ok {
		ensureKopiaConfig(dst).MetadataCacheMB = new(envCfg.KopiaMetadataCacheMB)
	}

	if envCfg.KopiaTmpfsSize != nil {
		ensureKopiaConfig(dst).TmpfsSize = envCfg.KopiaTmpfsSize
	}
}

func kopiaEnvResourceRequirements(envCfg workspacescontroller.StorageArchiveConfig) *corev1.ResourceRequirements {
	requests := resourceListFromCPUAndMemory(envCfg.KopiaCPURequest, envCfg.KopiaMemoryRequest)
	limits := resourceListFromCPUAndMemory(envCfg.KopiaCPULimit, envCfg.KopiaMemoryLimit)

	if len(requests) == 0 && len(limits) == 0 {
		return nil
	}

	return &corev1.ResourceRequirements{
		Requests: requests,
		Limits:   limits,
	}
}

func resourceListFromCPUAndMemory(cpu, mem *resource.Quantity) corev1.ResourceList {
	if cpu == nil && mem == nil {
		return nil
	}

	list := corev1.ResourceList{}
	if cpu != nil {
		list[corev1.ResourceCPU] = cpu.DeepCopy()
	}

	if mem != nil {
		list[corev1.ResourceMemory] = mem.DeepCopy()
	}

	return list
}

func ensureKopiaConfig(dst *managerconfig.StorageArchiveConfig) *managerconfig.KopiaConfig {
	if dst.Kopia == nil {
		dst.Kopia = &managerconfig.KopiaConfig{}
	}

	return dst.Kopia
}
