// Package podspec compiles logical rc runtime intents into target-platform
// Kubernetes objects and Pod-exec requests. It never inspects the manager's OS.
package podspec

import (
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/nekomeowww/rc/enva/pkg/envspec"
	"github.com/nekomeowww/rc/internal/common/podmanifest"
	processwire "github.com/nekomeowww/rc/internal/common/process"
)

// RCKubeDirectory is where a Linux runtime Pod holds the rc-kube and tini that
// the controller injects. The directory is an emptyDir volume, mounted read-only
// into every container that runs rc-kube.
const RCKubeDirectory = "/opt/rc/bin"

// NeedyDirectory holds the needy that the manager installs into a Linux
// runtime for a needy executor service.
const NeedyDirectory = "/opt/needy/bin"

// EnvironmentRoot is the directory that holds the Prefix environments of a
// runtime, one directory per environment.
const EnvironmentRoot = envspec.DefaultOverlayMountRoot

// RCKubeExecutable is the injected rc-kube in a Linux runtime Pod.
const RCKubeExecutable = RCKubeDirectory + "/" + runtimeContainerName

const (
	runtimeContainerName = podmanifest.RuntimeContainerName
	// imageExecutable is the rc-kube that an image provides on PATH. Linux
	// runtime Pods created before the controller injected rc-kube use it.
	imageExecutable   = runtimeContainerName
	windowsExecutable = "rc-kube.exe"
	darwinExecutable  = "/usr/local/bin/rc-kube"
	darwinHome        = "/Volumes/My Shared Files/home"
	// socketFlag and stateDirectoryFlag name the Supervisor endpoint and
	// process state directory flags of rc-kube run and rc-kube health.
	socketFlag         = podmanifest.SocketFlag
	stateDirectoryFlag = podmanifest.StateDirectoryFlag
)

// Darwin is the node OS label used by macOS virtual-kubelet providers. The
// Kubernetes PodOS API itself currently exposes only Linux and Windows, so
// Darwin Pods are selected by node label and intentionally omit spec.os.
const Darwin corev1.OSName = "darwin"

const (
	// VirtualKubeletProviderKey is the node label and taint key used by
	// Virtual Kubelet providers such as macos-vz and hyperv.
	//
	// Source: https://github.com/virtual-kubelet/virtual-kubelet/blob/v1.14.1/cmd/virtual-kubelet/internal/commands/root/opts.go#L41
	// NOTICE: upstream defines it as the default node taint key; the providers
	// rc targets also set it as a node label with the provider name.
	VirtualKubeletProviderKey = "virtual-kubelet.io/provider"
	// HyperVVirtualKubeletProvider is the provider value registered by the
	// Windows Hyper-V Virtual Kubelet provider (ADR 0015).
	HyperVVirtualKubeletProvider = "hyperv"
)

// IsHyperVVMPlacement reports whether a Windows workload targets a Hyper-V
// Virtual Kubelet node via its provider label or toleration.
func IsHyperVVMPlacement(osName corev1.OSName, nodeSelector map[string]string, tolerations []corev1.Toleration) bool {
	if osName != corev1.Windows {
		return false
	}

	if nodeSelector[VirtualKubeletProviderKey] == HyperVVirtualKubeletProvider {
		return true
	}

	for _, toleration := range tolerations {
		if toleration.Key != VirtualKubeletProviderKey || toleration.Value != HyperVVirtualKubeletProvider {
			continue
		}

		if toleration.Operator == "" || toleration.Operator == corev1.TolerationOpEqual {
			return true
		}
	}

	return false
}

// ErrUnsupportedOS reports an OS outside Kubernetes' Linux and Windows set.
var ErrUnsupportedOS = errors.New("unsupported runtime OS")

// ErrPlacementConflict reports an OS selector that contradicts the runtime OS.
var ErrPlacementConflict = errors.New("runtime OS conflicts with node selector")

// Placement contains the scheduling fields that must travel together with the
// runtime OS.
type Placement struct {
	NodeSelector     map[string]string
	Tolerations      []corev1.Toleration
	Affinity         *corev1.Affinity
	RuntimeClassName *string
}

// Target is the complete target-platform input understood by podspec.
type Target struct {
	OS        corev1.OSName
	Placement Placement
}

// Runtime is an immutable, validated target-platform compiler.
type Runtime struct {
	os        corev1.OSName
	layout    layout
	placement Placement
}

type layout struct {
	home, run            string
	executable, endpoint string
}

// Resolve validates and compiles an OS and its Kubernetes placement policy.
func Resolve(target Target) (Runtime, error) {
	osName := target.OS
	if osName == "" {
		osName = corev1.Linux
	}

	var targetLayout layout

	switch osName {
	case corev1.Linux:
		targetLayout = layout{home: "/home/agent", run: "/run/rc", executable: RCKubeExecutable, endpoint: "/run/rc/rc-kube.sock"}
	case corev1.Windows:
		// TODO: this home disagrees with the rc-kube compile-time Windows
		// layout (C:\home\agent in internal/common/podlayout/runtime_windows.go);
		// see the TODO there.
		targetLayout = layout{home: "/home/agent", run: "/run/rc", executable: windowsExecutable, endpoint: `\\.\pipe\rc-kube`}
	case Darwin:
		run := path.Join(darwinHome, ".rc", "run")
		targetLayout = layout{home: darwinHome, run: run, executable: darwinExecutable, endpoint: path.Join(run, "rc-kube.sock")}
	default:
		return Runtime{}, fmt.Errorf("%w: %q", ErrUnsupportedOS, osName)
	}

	selector := maps.Clone(target.Placement.NodeSelector)
	if selector == nil {
		selector = make(map[string]string)
	}

	if selected := selector[corev1.LabelOSStable]; selected != "" && selected != string(osName) {
		return Runtime{}, fmt.Errorf("%w: runtime is %s but selector requires %s", ErrPlacementConflict, osName, selected)
	}

	selector[corev1.LabelOSStable] = string(osName)

	placement := Placement{
		NodeSelector:     selector,
		Tolerations:      slices.Clone(target.Placement.Tolerations),
		RuntimeClassName: cloneStringPointer(target.Placement.RuntimeClassName),
	}
	if target.Placement.Affinity != nil {
		placement.Affinity = target.Placement.Affinity.DeepCopy()
	}

	return Runtime{os: osName, layout: targetLayout, placement: placement}, nil
}

// FromPod restores the target runtime recorded on an existing Pod. A Linux
// Pod created before the controller injected rc-kube keeps using the rc-kube
// of its image.
func FromPod(pod *corev1.Pod) (Runtime, error) {
	var osName corev1.OSName
	if pod.Spec.OS != nil {
		osName = pod.Spec.OS.Name
	} else {
		osName = corev1.OSName(pod.Spec.NodeSelector[corev1.LabelOSStable])
	}

	runtime, err := Resolve(Target{OS: osName, Placement: Placement{
		NodeSelector: pod.Spec.NodeSelector, Tolerations: pod.Spec.Tolerations,
		Affinity: pod.Spec.Affinity, RuntimeClassName: pod.Spec.RuntimeClassName,
	}})
	if err != nil {
		return Runtime{}, err
	}

	if runtime.os == corev1.Linux && !injectsRCKube(pod) {
		runtime.layout.executable = imageExecutable
	}

	return runtime, nil
}

// injectsRCKube reports whether the runtime container of a Pod starts the
// injected rc-kube.
func injectsRCKube(pod *corev1.Pod) bool {
	for _, container := range pod.Spec.Containers {
		if container.Name == runtimeContainerName {
			return len(container.Command) > 0 && container.Command[0] == RCKubeExecutable
		}
	}

	return false
}

// OS returns the validated Kubernetes Pod OS.
func (runtime Runtime) OS() corev1.OSName { return runtime.os }

// HomeDirectory returns the native home directory path of the runtime.
func (runtime Runtime) HomeDirectory() string { return runtime.layout.home }

// IsHyperVVM reports whether this Windows runtime targets a Hyper-V Virtual
// Kubelet node backed by per-Pod differencing VHDX virtual machines (ADR 0015).
func (runtime Runtime) IsHyperVVM() bool {
	return IsHyperVVMPlacement(runtime.os, runtime.placement.NodeSelector, runtime.placement.Tolerations)
}

// Executable returns the rc-kube that the runtime container runs.
func (runtime Runtime) Executable() string { return runtime.layout.executable }

// EnvironmentMountPath returns where a Prefix environment is mounted.
func (runtime Runtime) EnvironmentMountPath(name string) string {
	return runtime.MountPath(path.Join(EnvironmentRoot, name))
}

// EnvironmentConfigPath returns where the runtime mounts the files the
// controller renders for its environments: the activation file and the
// configs of replayed environments.
func (runtime Runtime) EnvironmentConfigPath() string {
	return runtime.join(runtime.layout.run, "environments")
}

// EnvironmentConfigFile returns the path of one file under
// EnvironmentConfigPath.
func (runtime Runtime) EnvironmentConfigFile(name string) string {
	return runtime.join(runtime.layout.run, "environments", name)
}

// ConfigMapMountPath returns the runtime-owned mount point for one ConfigMap.
func (runtime Runtime) ConfigMapMountPath(name string) string {
	return runtime.join(runtime.layout.run, "configmaps", name)
}

// SecretMountPath returns the runtime-owned mount point for one Secret.
func (runtime Runtime) SecretMountPath(name string) string {
	return runtime.join(runtime.layout.run, "secrets", name)
}

// SupportsDevicesMount reports whether the runtime can project the Workspace
// devices Secret into the Pod.
func (runtime Runtime) SupportsDevicesMount() bool {
	return runtime.os != Darwin && !runtime.IsHyperVVM()
}

// DevicesMountPath returns the runtime-owned mount point for hot-synced
// attached Device manifests and scoped bearer tokens.
func (runtime Runtime) DevicesMountPath() string {
	return runtime.join(runtime.layout.run, "devices")
}

// AgentCredentialMountPath returns the runtime-owned file mount path for one
// agent credential type (for example "codex" -> "<home>/.codex/auth.json").
// Returns ok=false for unrecognized agent types.
func (runtime Runtime) AgentCredentialMountPath(agent string) (string, bool) {
	switch agent {
	case "codex":
		return runtime.join(runtime.layout.home, ".codex", "auth.json"), true
	default:
		return "", false
	}
}

// SSHCredentialMountPath returns the runtime-owned path under <home>/.ssh for
// one projected SSH credential file.
func (runtime Runtime) SSHCredentialMountPath(filename string) string {
	return runtime.join(runtime.layout.home, ".ssh", filename)
}

// ProcessTarget identifies the rc-kube bridge inside an existing Pod.
func (runtime Runtime) ProcessTarget(namespace, pod, container string) processwire.Target {
	return processwire.Target{
		Namespace: namespace, Pod: pod, Container: container,
		Executable: runtime.layout.executable, Endpoint: runtime.layout.endpoint,
	}
}

// DefaultDirectory selects the runtime-owned directory used when a process did
// not request an explicit working directory.
type DefaultDirectory uint8

const (
	WorkspaceDirectory DefaultDirectory = iota
	HomeDirectory
)

// AgentProfile selects the private home for one agent type and credential.
type AgentProfile struct {
	Type       string
	Credential string
}

// ProcessIntent contains portable process inputs. rc-kube derives native paths
// after the request reaches the target node.
type ProcessIntent struct {
	ID, UID            string
	Command            []string
	WorkingDirectory   string
	DefaultDirectory   DefaultDirectory
	TTY                bool
	Environment        map[string]string
	AgentProfile       *AgentProfile
	CredentialFiles    map[string][]byte
	CredentialMounts   []processwire.CredentialMount
	ExposeCredentials  bool
	SSHConfigFragments map[string]string
	// Stdin keeps a non-TTY process's standard input open.
	Stdin bool
}

// Process compiles one logical process into the rc-kube wire request.
func (runtime Runtime) Process(intent ProcessIntent) processwire.StartRequest {
	environment := maps.Clone(intent.Environment)
	if environment == nil {
		environment = make(map[string]string)
	}

	var agentProfile *processwire.AgentRef

	if intent.AgentProfile != nil && intent.AgentProfile.Type != "" {
		credential := intent.AgentProfile.Credential
		if credential == "" {
			credential = "default"
		}

		agentProfile = &processwire.AgentRef{Type: intent.AgentProfile.Type, Credential: credential}
	}

	defaultDirectory := processwire.DefaultDirectoryWorkspace
	if intent.DefaultDirectory == HomeDirectory {
		defaultDirectory = processwire.DefaultDirectoryHome
	}

	return processwire.StartRequest{
		ID: intent.ID, UID: intent.UID, Command: slices.Clone(intent.Command),
		WorkingDirectory: intent.WorkingDirectory, DefaultDirectory: defaultDirectory,
		TTY: intent.TTY, Stdin: intent.Stdin, Environment: environment, Agent: agentProfile, ExposeCredentials: intent.ExposeCredentials,
		CredentialFiles: cloneFiles(intent.CredentialFiles), CredentialMounts: slices.Clone(intent.CredentialMounts),
		SSHConfigFragments: maps.Clone(intent.SSHConfigFragments),
	}
}

// MountPath maps an internal POSIX mount location onto the target drive.
// Relative inputs are anchored at "/" so Windows always receives a rooted
// drive path (C:\...) rather than a drive-relative path (C:...). Keeping the
// same suffix lets Git for Windows resolve Linux gitdir paths without
// mutating metadata on the shared PVC.
func (runtime Runtime) MountPath(location string) string {
	clean := path.Clean("/" + location)
	if runtime.os == corev1.Windows {
		return `C:` + strings.ReplaceAll(clean, "/", `\`)
	}

	return clean
}

// join joins logical POSIX path segments and renders the result once for the
// target OS.
func (runtime Runtime) join(parts ...string) string {
	return runtime.MountPath(path.Join(parts...))
}

func cloneFiles(files map[string][]byte) map[string][]byte {
	if files == nil {
		return nil
	}

	result := make(map[string][]byte, len(files))
	for name, data := range files {
		result[name] = slices.Clone(data)
	}

	return result
}

func cloneStringPointer(value *string) *string {
	if value == nil {
		return nil
	}

	cloned := *value

	return &cloned
}
