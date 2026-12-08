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

package rckube

import (
	"github.com/spf13/pflag"

	processruntime "github.com/nekomeowww/rc/internal/domain/workspaces/execution"
)

// runtimeOptions configures lifecycle actions, resident services, shell
// activation, and environment edit session tracking.
type runtimeOptions struct {
	initializeActions string
	encodedServices   string
	activationFile    string
	editSession       bool
}

func (o *runtimeOptions) addFlags(fs *pflag.FlagSet) {
	fs.StringVar(&o.initializeActions, "initialize-actions", "",
		"Lifecycle actions run in the runtime container before readiness")
	fs.StringVar(&o.encodedServices, "services", "",
		"Base64url-encoded resident services to keep running")
	fs.StringVar(&o.activationFile, processruntime.ActivationFileFlag, "",
		"JSON runtime activation file whose scripts enva and new shells use")
	fs.BoolVar(&o.editSession, processruntime.EditSessionFlag, false,
		"Snapshot the files of an environment edit session when it starts, for env propose")
}
