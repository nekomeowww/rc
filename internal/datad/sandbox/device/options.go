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

package device

import "github.com/nekomeowww/rc/internal/datad/grpc/clients/devicesv1"

// DefaultInternalLifecyclePort is the dedicated controller-only internal gRPC
// port served by rc-kube inside Device Pods.
const DefaultInternalLifecyclePort = devicesv1.DefaultInternalLifecyclePort

type stopOptions struct {
	force bool
}

// StopOption configures Stop or Reboot behavior on a Driver.
type StopOption func(*stopOptions)

// WithForce requests immediate termination without graceful guest shutdown.
func WithForce() StopOption {
	return func(o *stopOptions) {
		o.force = true
	}
}

func applyStopOptions(opts []StopOption) stopOptions {
	var cfg stopOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	return cfg
}
