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

package needy

import (
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/apimachinery/pkg/util/validation"

	workspacesv1alpha1 "github.com/nekomeowww/rc/apis/kubernetes/workspaces/v1alpha1"
)

// How rc names and places needy in a namespace. pkg/needy knows needy's
// formats; these are rc's own choices.
const (
	// needyDaemonName names the namespace's daemon Deployment and Service.
	needyDaemonName = "needy-daemon"
	// needyControlPort serves the daemon's gRPC API.
	needyControlPort = 7400
	// needyGatewayPort is the daemon's shared actor gateway.
	needyGatewayPort = 7401
	// needyBridgeDefaultPort is the default TCP port for per-Actor bridge Pods.
	needyBridgeDefaultPort = 7788
	// needyBridgePortName is the named TCP containerPort on bridge Pods.
	needyBridgePortName = "bridge"
	// CredentialKey is the credential key in a runner Secret.
	CredentialKey = "credential"
	// needyFilesSecretName holds the daemon's static runners and clients
	// files, which hold only hashes.
	needyFilesSecretName = "needy-daemon-files"
	// needyRunnersFileKey and needyClientsFileKey are the files in it.
	needyRunnersFileKey = "runners.yaml"
	needyClientsFileKey = "clients.yaml"
	// needyClientSecretName holds the manager's admin client token; only the
	// manager reads it.
	needyClientSecretName = "needy-daemon-client"
	// needyClientTokenKey is the token in it.
	needyClientTokenKey = "token"
	// needyControllerClientName is the manager's static client on every
	// daemon; traces name it client:rc-controller.
	needyControllerClientName = "rc-controller"
	// needyStateClaimName is the daemon's state volume when a storage class
	// is configured.
	needyStateClaimName = "needy-daemon-state"
	// needyMetadataCIDR is the cloud metadata address, which no needy Pod may
	// reach.
	needyMetadataCIDR = "169.254.169.254/32"
	// workspaceManagedByLabel identifies Pods owned by a Workspace.
	workspaceManagedByLabel = "workspaces.rc.ayaka.io/workspace"
)

// Values of workspacesv1alpha1.NeedyComponentLabel.
const (
	needyComponentDaemon   = "daemon"
	needyComponentClient   = "client"
	needyComponentExecutor = "executor"
	needyComponentActor    = "actor"
	needyComponentBridge   = workspacesv1alpha1.NeedyComponentBridge
)

// DaemonAddress is the daemon's control address in a namespace.
func DaemonAddress(namespace string) string {
	return fmt.Sprintf("%s.%s.svc:%d", needyDaemonName, namespace, needyControlPort)
}

// needyGatewayAddress is the daemon's gateway address in a namespace.
func needyGatewayAddress(namespace string) string {
	return fmt.Sprintf("%s.%s.svc:%d", needyDaemonName, namespace, needyGatewayPort)
}

// ExecutorSecretName holds a Workspace's executor runner credential.
func ExecutorSecretName(workspace string) string {
	return workspace + "-needy-runner"
}

// WorkspaceRunnerName is the executor runner name of a Workspace.
func WorkspaceRunnerName(workspace string) string {
	return needyRunnerName("ws-", workspace)
}

// needyActorRunnerName is the actor runner name of an Actor. The UID makes it
// fresh for every Actor, because needy refuses to mint a name that a live
// runner still holds.
func needyActorRunnerName(uid string) string {
	return "actor-" + strings.ReplaceAll(uid, "-", "")[:12]
}

// needyRunnerName joins prefix and name into a runner name, which needy
// requires to be a DNS label. A name that does not fit keeps its start and
// gets a hash of the whole name, as Kubernetes names generated objects.
func needyRunnerName(prefix, name string) string {
	if len(prefix)+len(name) <= validation.DNS1123LabelMaxLength {
		return prefix + name
	}

	hasher := fnv.New32a()
	_, _ = hasher.Write([]byte(name))
	suffix := "-" + rand.SafeEncodeString(strconv.FormatUint(uint64(hasher.Sum32()), 10))
	keep := validation.DNS1123LabelMaxLength - len(prefix) - len(suffix)

	return prefix + strings.TrimRight(name[:keep], "-") + suffix
}

// actorBridgePodName names the per-Actor bridge Pod for one endpoint executor.
// Incorporating the Actor UID prevents a recreated Actor with the same name
// from colliding with a terminating bridge Pod. The executor name is normalized
// to a lowercase DNS-1123 label fragment so names with uppercase letters or
// underscores produce a valid Pod name.
func actorBridgePodName(actor *workspacesv1alpha1.Actor, executorName string) string {
	sanitized := strings.ToLower(strings.ReplaceAll(executorName, "_", "-"))
	sanitized = strings.Trim(sanitized, "-")
	prefix := actor.Name + "-bridge-"

	if actor.UID == "" && sanitized != "" && sanitized == executorName && len(prefix)+len(sanitized) <= validation.DNS1123LabelMaxLength {
		return prefix + sanitized
	}

	hasher := fnv.New32a()
	_, _ = hasher.Write([]byte(actor.Name))
	_, _ = hasher.Write([]byte{0})

	if actor.UID != "" {
		_, _ = hasher.Write([]byte(actor.UID))
		_, _ = hasher.Write([]byte{0})
	}

	_, _ = hasher.Write([]byte(executorName))
	suffix := "-" + rand.SafeEncodeString(strconv.FormatUint(uint64(hasher.Sum32()), 10))

	base := prefix + sanitized
	if maxBase := validation.DNS1123LabelMaxLength - len(suffix); len(base) > maxBase {
		base = base[:maxBase]
	}

	return strings.TrimRight(base, "-") + suffix
}
