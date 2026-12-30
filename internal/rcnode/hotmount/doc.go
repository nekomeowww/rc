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
// Package hotmountctrl is rc-node's hot-mount reconciler (ADR 0018). It
// watches the Workspace and carrier Pods of its node, attaches the hot
// mounts a Workspace Pod's annotation asks for below its bus volumes,
// detaches the rest once nothing holds them, reports each mount as a Pod
// condition, and releases carrier Pods no attachment needs.
//
// It is a node agent, not a controller-runtime controller, but it uses the
// file names of the controller package layout (CONTRIBUTING.md):
//
//	controller.go   Controller, Config, the work queue, and queries over the
//	                records of every Pod on the node
//	watches.go      Pod informer handlers
//	pass.go         one pass over one Workspace Pod, and its outcome: what
//	                the pass found and the condition of each mount
//	attach.go       the planner (what to attach and detach, from the record
//	                alone) and the steps that keep a wanted mount attached
//	mount.go        host: attach, detach, and the holder scan on the node
//	carrier.go      where a claim's volume is published, and releasing
//	                carrier Pods
//	cri.go          the CRI client and revalidation in every container that
//	                mounts the bus
//	conditions.go   the Pod status patch
//
// Only host changes the node: the mount table, a container's namespaces,
// and commands in containers. The pass orders host calls around the record
// writes in nodestate, so a restart resumes from the last step that may
// have happened.
package hotmountctrl
