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
// Package rcnode wires rc-node, the node plugin of Worktree hot mounts
// (ADR 0018). Run starts the packages below on one node:
//
//	csiserver   the CSI services kubelet calls to publish the bus volumes
//	hotmount    the reconciler that attaches and detaches the hot mounts
//	nodestate   what both keep below the state directory, and their lock
//	hostmount   the host mount table, which both change
package rcnode
