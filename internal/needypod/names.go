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
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/nekomeowww/rc/apis/kubernetes/metadata"
	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// How rc names and places needy in a namespace. pkg/needy knows needy's
// formats; these are rc's own Kubernetes choices.
const (
	// DaemonName names the namespace's daemon Deployment and Service.
	DaemonName = "needy-daemon"
	// ControlPort serves the daemon's gRPC API.
	ControlPort = 7400
	// GatewayPort is the daemon's shared actor gateway.
	GatewayPort = 7401
	// BridgeDefaultPort is the default TCP port for per-Actor bridge Pods.
	BridgeDefaultPort = 7788
	// BridgePortName is the named TCP containerPort on bridge Pods.
	BridgePortName = "bridge"
	// CredentialKey is the credential key in a runner Secret.
	CredentialKey = "credential"
	// FilesSecretName holds the daemon's static runners and clients
	// files, which hold only hashes.
	FilesSecretName = "needy-daemon-files"
	// RunnersFileKey and ClientsFileKey are the files in FilesSecretName.
	RunnersFileKey = "runners.yaml"
	ClientsFileKey = "clients.yaml"
	// ClientSecretName holds the manager's admin client token; only the
	// manager reads it.
	ClientSecretName = "needy-daemon-client"
	// ClientTokenKey is the token key in ClientSecretName.
	ClientTokenKey = "token"
	// ControllerClientName is the manager's static client on every
	// daemon; traces name it client:rc-controller.
	ControllerClientName = "rc-controller"
	// StateClaimName is the daemon's state volume when a storage class
	// is configured.
	StateClaimName = "needy-daemon-state"
	// MetadataCIDR is the cloud metadata address, which no needy Pod may
	// reach.
	MetadataCIDR = "169.254.169.254/32"
	// WorkspaceManagedByLabel identifies Pods owned by a Workspace.
	WorkspaceManagedByLabel = metadata.LabelWorkspace

	// DaemonUser runs the daemon, actor runner, and bridge containers. It is
	// the user of the needy image.
	DaemonUser = int64(1000)

	// ActorRunnerContainer is the container name of an actor runner Pod.
	ActorRunnerContainer = "runner"
	// ActorBridgeContainer is the container name of a per-Actor bridge Pod.
	ActorBridgeContainer = "bridge"
	// ActorProxyVolume is the volume name for proxy credentials in actor Pods.
	ActorProxyVolume = "proxy"

	// ActorStartGrace covers the runner Pod's start, the base image download,
	// and image preparation before the run can start.
	ActorStartGrace = 15 * time.Minute
	// ActorDefaultMaxRunDuration applies when the API default is absent.
	ActorDefaultMaxRunDuration = 2 * time.Hour

	// NetworkPolicy names in a namespace that runs needy.
	ActorPolicyName  = "needy-actor"
	DaemonPolicyName = "needy-daemon"
	BridgePolicyName = "needy-bridge"
)

// Component identifies a needy Kubernetes resource component in
// workspacesv1alpha1.NeedyComponentLabel.
type Component string

// Values of workspacesv1alpha1.NeedyComponentLabel.
const (
	ComponentDaemon   Component = "daemon"
	ComponentClient   Component = "client"
	ComponentExecutor Component = "executor"
	ComponentActor    Component = "actor"
	ComponentBridge   Component = Component(workspacesv1alpha1.NeedyComponentBridge)
)

// String returns the label value for the component.
func (c Component) String() string {
	return string(c)
}

// DaemonAddress is the daemon's control address in a namespace.
func DaemonAddress(namespace string) string {
	return fmt.Sprintf("%s.%s.svc:%d", DaemonName, namespace, ControlPort)
}

// GatewayAddress is the daemon's gateway address in a namespace.
func GatewayAddress(namespace string) string {
	return fmt.Sprintf("%s.%s.svc:%d", DaemonName, namespace, GatewayPort)
}

// ExecutorSecretName holds a Workspace's executor runner credential.
func ExecutorSecretName(workspace string) string {
	return workspace + "-needy-runner"
}

// WorkspaceRunnerName is the executor runner name of a Workspace.
func WorkspaceRunnerName(workspace string) string {
	return runnerName("ws-", workspace)
}

// ActorRunnerName is the actor runner name of an Actor. The UID makes it
// fresh for every Actor, because needy refuses to mint a name that a live
// runner still holds.
func ActorRunnerName(uid string) string {
	return "actor-" + shortUID(uid, 12)
}

// ActorPodName names the ephemeral actor runner Pod of an Actor.
func ActorPodName(actor *workspacesv1alpha1.Actor) string {
	return actor.Name + "-runner"
}

// ActorCredentialSecretName names the runner credential Secret of an Actor.
func ActorCredentialSecretName(actor *workspacesv1alpha1.Actor) string {
	return actor.Name + "-needy-runner"
}

// ActorRunName names the run in needy. needy run names are not unique; the
// UID suffix keeps a lookup after a crash unambiguous.
func ActorRunName(actor *workspacesv1alpha1.Actor) string {
	return actor.Name + "-" + shortUID(string(actor.UID), 8)
}

// ActorProxyPolicyName names the NetworkPolicy that admits one Actor to its proxy.
func ActorProxyPolicyName(actor *workspacesv1alpha1.Actor) string {
	return actor.Name + "-needy-proxy"
}

// ActorBridgePodName names the per-Actor bridge Pod for one endpoint executor.
// Incorporating the Actor UID prevents a recreated Actor with the same name
// from colliding with a terminating bridge Pod. The executor name is normalized
// to a lowercase DNS-1123 label fragment so names with uppercase letters or
// underscores produce a valid Pod name.
func ActorBridgePodName(actor *workspacesv1alpha1.Actor, executorName string) string {
	sanitized := strings.ToLower(strings.ReplaceAll(executorName, "_", "-"))
	sanitized = strings.Trim(sanitized, "-")
	prefix := actor.Name + "-bridge-"

	if actor.UID == "" && sanitized != "" && sanitized == executorName && len(prefix)+len(sanitized) <= validation.DNS1123LabelMaxLength {
		return prefix + sanitized
	}

	hashParts := []string{actor.Name}
	if actor.UID != "" {
		hashParts = append(hashParts, string(actor.UID))
	}

	hashParts = append(hashParts, executorName)

	return hashDNSLabel(prefix+sanitized, hashParts...)
}

// runnerName joins prefix and name into a runner name, which needy
// requires to be a DNS label. A name that does not fit keeps its start and
// gets a hash of the whole name, as Kubernetes names generated objects.
func runnerName(prefix, name string) string {
	if len(prefix)+len(name) <= validation.DNS1123LabelMaxLength {
		return prefix + name
	}

	return hashDNSLabel(prefix+name, name)
}

// hashDNSLabel builds a DNS-1123 label from base and a short FNV-32a hash
// suffix computed over hashParts (separated by NUL bytes), truncating base so
// the result fits within validation.DNS1123LabelMaxLength.
func hashDNSLabel(base string, hashParts ...string) string {
	hasher := fnv.New32a()

	for i, part := range hashParts {
		if i > 0 {
			_, _ = hasher.Write([]byte{0})
		}

		_, _ = hasher.Write([]byte(part))
	}

	suffix := "-" + rand.SafeEncodeString(strconv.FormatUint(uint64(hasher.Sum32()), 10))
	if maxBase := validation.DNS1123LabelMaxLength - len(suffix); len(base) > maxBase {
		base = base[:maxBase]
	}

	return strings.TrimRight(base, "-") + suffix
}

func shortUID(uid string, maxLen int) string {
	compact := strings.ReplaceAll(uid, "-", "")
	if len(compact) > maxLen {
		return compact[:maxLen]
	}

	return compact
}
