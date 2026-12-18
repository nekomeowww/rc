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

	"github.com/nekomeowww/rc/internal/managerconfig"
	"github.com/nekomeowww/rc/internal/storagearchive"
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

// supplied checks presence before projecting parsed startup values into the
// manager document. Defaults from the flag parser must not override YAML.
type supplied func(string) bool

func (has supplied) value[T any](name string, value T) T {
	if has(name) {
		return value
	}

	var zero T

	return zero
}

func (has supplied) pointer[T any](name string, value T) *T {
	if !has(name) {
		return nil
	}

	return new(value)
}

// BuildExplicitOverlay extracts only flags supplied by the operator.
func BuildExplicitOverlay(fs *pflag.FlagSet, opts Options) (managerconfig.ManagerConfig, error) {
	docker, err := opts.Docker.Build()
	if err != nil {
		return managerconfig.ManagerConfig{}, fmt.Errorf("build explicit Docker flags: %w", err)
	}

	needy, err := opts.Needy.parse()
	if err != nil {
		return managerconfig.ManagerConfig{}, fmt.Errorf("build explicit Needy flags: %w", err)
	}

	flag := supplied(fs.Changed)

	return managerconfig.ManagerConfig{
		Runtime: managerconfig.RuntimeConfig{
			RunnerImage:         flag.value("runner-image", opts.Runtime.RunnerImage),
			WindowsRunnerImage:  flag.value("windows-runner-image", opts.Runtime.WindowsRunnerImage),
			DarwinRunnerImage:   flag.value("darwin-runner-image", opts.Runtime.DarwinRunnerImage),
			DarwinWorkspaceRoot: flag.value("darwin-workspace-root", opts.Runtime.DarwinWorkspaceRoot),
			LXCFSDir:            flag.value("lxcfs-dir", opts.Runtime.LXCFSDir),
			RCKubeImage:         flag.value("rc-kube-image", opts.Runtime.RCKubeImage),
			EnvToolsImage:       flag.value("env-tools-image", opts.Runtime.EnvToolsImage),
			PodLevelResources:   flag.pointer("enable-pod-level-resources", opts.Runtime.PodLevelResources),
		},
		GPU: managerconfig.GPUConfig{
			Resource:       flag.value("gpu-resource", opts.GPU.Resource),
			MemoryResource: flag.value("gpu-memory-resource", opts.GPU.MemoryResource),
			CoresResource:  flag.value("gpu-cores-resource", opts.GPU.CoresResource),
		},
		DataPlane: managerconfig.DataPlaneConfig{
			GatewaySPIFFEID:      flag.value("data-plane-gateway-spiffe-id", opts.DataPlane.GatewaySPIFFEID),
			SPIFFESocketDir:      flag.value("data-plane-spiffe-socket-dir", opts.DataPlane.SPIFFESocketDir),
			PodCertificateSigner: flag.value("data-plane-pod-certificate-signer", opts.DataPlane.PodCertificateSigner),
		},
		Docker: managerconfig.DockerConfig{
			RuntimeClass:              flag.value("docker-runtime-class", docker.RuntimeClass),
			AllowUnsafeDefaultRuntime: flag.pointer("docker-allow-unsafe-default-runtime", docker.AllowUnsafeDefaultRuntime),
			DinDImage:                 flag.value("docker-dind-image", docker.DinDImage),
			NodeSelector:              flag.value("docker-node-selector", docker.NodeSelector),
			Tolerations:               flag.value("docker-tolerations", docker.Tolerations),
			StorageClass:              flag.value("docker-storage-class", docker.StorageClass),
			StorageVolumeMode:         flag.value("docker-storage-volume-mode", docker.StorageVolumeMode),
			DefaultStorage:            flag.pointer("docker-default-storage", docker.DefaultStorage.DeepCopy()),
			RegistryMirror:            flag.value("docker-registry-mirror", docker.RegistryMirror),
			Lazy:                      flag.pointer("docker-lazy", docker.Lazy),
		},
		Needy: managerconfig.NeedyConfig{
			KVMGroup:            flag.pointer("needy-kvm-group", needy.KVMGroup),
			ControllerNamespace: flag.value("needy-controller-namespace", needy.ControllerNamespace),
			Image:               flag.value("needy-image", needy.Image),
			KVMResource:         flag.value("needy-kvm-resource", string(needy.KVMResource)),
			KVMNodeSelector:     flag.value("needy-kvm-node-selector", needy.KVMNodeSelector),
			KVMTolerations:      flag.value("needy-kvm-tolerations", needy.KVMTolerations),
			DaemonKVM:           flag.pointer("needy-daemon-kvm", needy.DaemonKVM),
			DaemonStorageClass:  flag.value("needy-daemon-storage-class", needy.DaemonStorageClass),
			GatewayBlockCIDRs:   flag.value("needy-gateway-block-cidrs", needy.GatewayBlockCIDRs),
			NetworkPolicies:     flag.pointer("needy-network-policies", needy.NetworkPolicies),
		},
	}, nil
}

// Archive credentials stay in storagearchive.Config. Only non-secret manager
// fields explicitly set in the environment participate in the cascade.
func archiveEnvironment(cfg storagearchive.Config) managerconfig.ManagerConfig {
	env := supplied(func(key string) bool {
		_, ok := os.LookupEnv(key)
		return ok
	})
	kopia := managerconfig.KopiaConfig{
		Image:           env.value("RC_ARCHIVE_KOPIA_IMAGE", cfg.KopiaImage),
		ContentCacheMB:  env.pointer("RC_ARCHIVE_KOPIA_CONTENT_CACHE_MB", cfg.KopiaContentCacheMB),
		MetadataCacheMB: env.pointer("RC_ARCHIVE_KOPIA_METADATA_CACHE_MB", cfg.KopiaMetadataCacheMB),
		TmpfsSize:       cfg.KopiaTmpfsSize,
		Resources:       kopiaEnvResourceRequirements(cfg),
	}
	archive := managerconfig.StorageArchiveConfig{
		ClusterName:       env.value("RC_ARCHIVE_CLUSTER_NAME", cfg.ClusterName),
		Bucket:            env.value("RC_ARCHIVE_S3_BUCKET", cfg.DefaultBucket),
		Region:            env.value("RC_ARCHIVE_AWS_REGION", cfg.DefaultRegion),
		Endpoint:          env.value("RC_ARCHIVE_S3_ENDPOINT", cfg.Endpoint),
		DisableTLS:        env.pointer("RC_ARCHIVE_S3_DISABLE_TLS", cfg.DisableTLS),
		AccessRoleARN:     env.value("RC_ARCHIVE_ACCESS_ROLE_ARN", cfg.AccessRoleARN),
		AfterSuspended:    env.pointer("RC_ARCHIVE_AFTER_SUSPENDED", metav1.Duration{Duration: cfg.DefaultAfterSuspended}),
		SessionDuration:   env.pointer("RC_ARCHIVE_SESSION_DURATION", metav1.Duration{Duration: cfg.SessionDuration}),
		BlockArchiveImage: env.value("RC_ARCHIVE_BLOCK_ARCHIVE_IMAGE", cfg.BlockArchiveImage),
		HoldImage:         env.value("RC_ARCHIVE_HOLD_IMAGE", cfg.HoldImage),
		Format:            env.value("RC_ARCHIVE_FORMAT", cfg.Format),
		RestoreParallel:   env.pointer("RC_ARCHIVE_RESTORE_PARALLEL", cfg.RestoreParallel),
		RestoreMode:       env.value("RC_ARCHIVE_RESTORE_MODE", cfg.RestoreMode),
	}
	if kopia.Image != "" || kopia.Resources != nil || kopia.ContentCacheMB != nil || kopia.MetadataCacheMB != nil || kopia.TmpfsSize != nil {
		archive.Kopia = &kopia
	}

	return managerconfig.ManagerConfig{StorageArchive: archive}
}

func kopiaEnvResourceRequirements(envCfg storagearchive.Config) *corev1.ResourceRequirements {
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
