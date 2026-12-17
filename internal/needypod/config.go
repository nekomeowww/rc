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

package needypod

import (
	"maps"
	"slices"

	"github.com/nekomeowww/rc/internal/managerconfig"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// Config is the manager's needy configuration. needy is off while Image
// is empty.
type Config struct {
	// Image provides needy at needy.ImageExecutable, a shell, and CA roots.
	// The daemon and the actor runner run in it; Workspaces copy needy from
	// it.
	Image string
	// KVMResource is the extended resource that exposes /dev/kvm.
	KVMResource corev1.ResourceName
	// KVMNodeSelector and KVMTolerations place Pods that need KVM.
	KVMNodeSelector labels.Set
	KVMTolerations  []corev1.Toleration
	// KVMGroup is the group that owns /dev/kvm on the KVM nodes. Zero adds no
	// supplemental group.
	KVMGroup int64
	// DaemonKVM places the daemon on a KVM node with the KVM device, so it can
	// build image steps itself.
	DaemonKVM bool
	// DaemonStorageClass keeps the daemon's state on a PersistentVolumeClaim.
	// Empty keeps it in an emptyDir, which loses run history and the daemon's
	// records on every restart.
	DaemonStorageClass string
	// GatewayBlockCIDRs are ranges that the actor gateway refuses: the
	// cluster's Pod, Service, and node ranges. With NetworkPolicies, the
	// policies exclude them from the internet too.
	GatewayBlockCIDRs []string
	// NetworkPolicies makes the manager keep NetworkPolicies for the daemon
	// and the actor runners. It needs a CNI that enforces them.
	NetworkPolicies bool
	// ControllerNamespace is the manager's namespace, whose manager Pods may
	// reach each daemon under NetworkPolicies. Empty admits no manager Pod,
	// which suits a manager outside the cluster that uses a port-forward.
	ControllerNamespace string
}

// IsEnabled reports whether the manager runs needy.
func (config Config) IsEnabled() bool {
	return config.Image != ""
}

// ActorUnavailableReason says why Actors cannot run, or is empty when they
// can.
func (config Config) ActorUnavailableReason() string {
	switch {
	case !config.IsEnabled():
		return "the manager has no needy image (--needy-image)"
	case config.KVMResource == "":
		return "the manager has no KVM resource (--needy-kvm-resource)"
	}

	return ""
}

// ResolveConfig reads one immutable snapshot per reconcile. The fallback is
// used by standalone reconcilers; manager registrations always share a Store.
func ResolveConfig(store *managerconfig.Store, fallback Config) Config {
	if store == nil {
		return fallback
	}

	snapshot := store.Current()
	if snapshot == nil {
		return fallback
	}

	cfg := snapshot.Config.Needy

	out := Config{
		Image:               cfg.Image,
		KVMResource:         corev1.ResourceName(cfg.KVMResource),
		KVMNodeSelector:     labels.Set(maps.Clone(cfg.KVMNodeSelector)),
		KVMTolerations:      slices.Clone(cfg.KVMTolerations),
		DaemonStorageClass:  cfg.DaemonStorageClass,
		GatewayBlockCIDRs:   slices.Clone(cfg.GatewayBlockCIDRs),
		ControllerNamespace: cfg.ControllerNamespace,
	}
	if cfg.KVMGroup != nil {
		out.KVMGroup = *cfg.KVMGroup
	}

	if cfg.DaemonKVM != nil {
		out.DaemonKVM = *cfg.DaemonKVM
	}

	if cfg.NetworkPolicies != nil {
		out.NetworkPolicies = *cfg.NetworkPolicies
	}

	return out
}
