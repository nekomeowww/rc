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

package main

import (
	"time"

	"github.com/nekomeowww/rc/internal/rckube/dockerd"
)

// The stop shares of the Modules rc-kube runs: how long the Runner waits for
// each Module to stop (module.Registration.StopTimeout). The shares of one
// container add up to at most its budget in podmanifest (RuntimeStopBudget,
// DockerStopBudget, or TerminationGracePeriod for the Device container),
// which NewRunner checks and TestStopBudget exercises. The share of the
// Supervisor Module is supervisor.Supervisor.StopTimeout, which follows
// --stop-grace.
//
// NOTICE: with the default --stop-grace the runtime container uses its whole
// budget: four start-only Modules (shell activation, edit session, initialize
// actions, Data Plane identity) 4 * 250ms = 1s, the Supervisor 22s, three
// Data Plane listeners 3 * 5s = 15s, and the health listener 2s: 1s + 22s +
// 15s + 2s = 40s = RuntimeStopBudget.
const (
	// startOnlyStopShare is the share of a Module without Serve whose Stop,
	// if any, only closes what Start opened, such as the Data Plane identity
	// source. It mostly bounds the wait for a start still running at
	// shutdown, such as initialize actions, which gains nothing from a longer
	// wait.
	startOnlyStopShare = 250 * time.Millisecond
	// opsServerStopShare covers the shutdown timeout of the health listener
	// (defaultShutdownTimeout, 2s, in pkg/opshttp/server.go).
	opsServerStopShare = 2 * time.Second
	// dataPlaneStopShare covers the 5s graceful shutdown of each Data Plane
	// listener: defaultShutdownTimeout in internal/datad/sandbox/host.go for
	// envd and execd, and the Shutdown timeout in
	// internal/datad/sshserver/server.go for SSH.
	//
	// NOTICE: the SSH server then waits for its open sessions without a
	// bound; the share is where the Runner stops waiting for it.
	dataPlaneStopShare = 5 * time.Second
	// dockerdStopShare covers the wait for dockerd after SIGTERM
	// (dockerd.DefaultStopTimeout) and the exit of its killed process group.
	dockerdStopShare = dockerd.DefaultStopTimeout + 2*time.Second
	// deviceStopShare covers the device Module Stop: each gRPC server gets
	// 5s to stop gracefully and 5s more by force, then the guest gets 5s
	// (shutdownTimeout in internal/datad/deviceserver/module.go): 25s.
	deviceStopShare = 30 * time.Second
)
