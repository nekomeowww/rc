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

package execution

// Flags of the rc-kube env commands, which the Pods that rc renders pass and
// rc-kube defines.
const (
	// EnvConfigFlag names the builder config JSON of an env command.
	EnvConfigFlag = "config"
	// EnvTerminationLogFlag names the termination log an env command writes
	// its result to.
	EnvTerminationLogFlag = "termination-log"
	// EnvResultFlag names the file `rc-kube env apply` writes its result to.
	EnvResultFlag = "result"
	// EnvPrefixFlag names the directory of a Prefix environment that
	// `rc-kube env apply` exports to the steps.
	EnvPrefixFlag = "prefix"
	// EnvMarkerFlag names the file that records a replay `rc-kube env apply`
	// does not repeat.
	EnvMarkerFlag = "marker"
	// EnvSeedSourceFlag and EnvSeedTargetFlag name the directories `rc-kube
	// env seed` copies from and into.
	EnvSeedSourceFlag = "from"
	EnvSeedTargetFlag = "to"
)
