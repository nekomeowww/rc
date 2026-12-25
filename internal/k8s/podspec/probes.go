package podspec

import (
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

const (
	// HealthPort is the TCP port where the Linux runtime container exposes /healthz
	// for Kubelet HTTPGet StartupProbe and ReadinessProbe checks.
	HealthPort = int32(18080)
	// HealthPath is the HTTP path served by rc-kube's health listener.
	HealthPath           = "/healthz"
	healthListenArgument = "--health-listen"
)

// NOTICE: On Linux, StartupProbe and ReadinessProbe use HTTPGet on /healthz
// instead of Exec (`rc-kube health`). Kubelet Exec probes traverse
// CRI -> containerd-shim -> kata-agent and fork/exec the ~30MB Go rc-kube
// binary on every 1s tick inside Kata microVMs, adding CPU jitter and
// multi-hundred-millisecond readiness latency. HTTPGet hits an in-process
// handler with zero process spawning and only returns 200 OK once the Unix
// supervisor socket is bound. Host is left empty so Kubelet dials the Pod IP.
// Non-Linux Pods (Windows) retain Exec probes because they run the image's own
// rc-kube binary rather than the controller-injected binary.
func (runtime Runtime) startupProbe() *corev1.Probe {
	if runtime.os == corev1.Linux {
		return &corev1.Probe{
			HTTPGet: &corev1.HTTPGetAction{
				Path:   HealthPath,
				Port:   intstr.FromInt32(HealthPort),
				Scheme: corev1.URISchemeHTTP,
			},
			PeriodSeconds:    1,
			TimeoutSeconds:   1,
			FailureThreshold: 60,
		}
	}

	return &corev1.Probe{
		Exec: &corev1.ExecAction{
			Command: []string{runtime.layout.executable, "health", socketArgument, runtime.layout.endpoint},
		},
		PeriodSeconds:    1,
		TimeoutSeconds:   2,
		FailureThreshold: 60,
	}
}

func (runtime Runtime) readinessProbe() *corev1.Probe {
	if runtime.os == corev1.Linux {
		return &corev1.Probe{
			HTTPGet: &corev1.HTTPGetAction{
				Path:   HealthPath,
				Port:   intstr.FromInt32(HealthPort),
				Scheme: corev1.URISchemeHTTP,
			},
			PeriodSeconds:  1,
			TimeoutSeconds: 1,
		}
	}

	return &corev1.Probe{
		Exec: &corev1.ExecAction{
			Command: []string{runtime.layout.executable, "health", socketArgument, runtime.layout.endpoint},
		},
		PeriodSeconds:  1,
		TimeoutSeconds: 3,
	}
}
