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

// Feature flag groups for the controller manager (keep main.go a thin wiring entrypoint):
//   - Server    (options_server.go):    --metrics-*, --webhook-*, --health-probe-bind-address, --leader-elect, --max-concurrent-reconciles, --enable-http2
//   - Runtime   (options_runtime.go):   --runner-image, --windows/darwin-runner-image, --darwin-workspace-root, --lxcfs-dir, --rc-kube-image, --env-tools-image
//   - GPU       (options_gpu.go):       --gpu-resource, --gpu-memory-resource, --gpu-cores-resource
//   - Needy     (options_needy.go):     --needy-*
//   - DataPlane (options_dataplane.go): --data-plane-gateway-spiffe-id, --data-plane-spiffe-socket-dir, --data-plane-pod-certificate-signer
//   - Docker    (options_docker.go):    --docker-*

package main

import "github.com/spf13/pflag"

// Options aggregates all feature flag groups accepted by the controller manager.
type Options struct {
	Server    ServerOptions
	Config    ConfigOptions
	Runtime   RuntimeOptions
	GPU       GPUOptions
	Needy     NeedyOptions
	DataPlane DataPlaneOptions
	Docker    DockerOptions
}

// AddFlags binds every feature flag group onto fs.
func (o *Options) AddFlags(fs *pflag.FlagSet) {
	o.Server.AddFlags(fs)
	o.Config.AddFlags(fs)
	o.Runtime.AddFlags(fs)
	o.GPU.AddFlags(fs)
	o.Needy.AddFlags(fs)
	o.DataPlane.AddFlags(fs)
	o.Docker.AddFlags(fs)
}
