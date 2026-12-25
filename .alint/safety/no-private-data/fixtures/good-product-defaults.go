/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
*/

package fixtures

import (
	"github.com/nekomeowww/fo"
	"github.com/samber/lo"

	"github.com/nekomeowww/rc/internal/objects/widgets"
)

// leaderElectionID is the kubebuilder leader election ID, derived from the
// API group domain in the PROJECT file.
const leaderElectionID = "4c7d1e2a.rc.ayaka.io"

// The runtime image creates this user and home directory.
const (
	agentUser = "agent"
	agentHome = "/home/agent"
	agentUID  = 1000
)

// sharedHome is where the macOS VM runtime mounts the shared Home folder.
const sharedHome = "/Volumes/My Shared Files/home"

// The widget phases live in internal/objects/widgets/phase.go.
var _ = widgets.Kind

var (
	_ = fo.May[int]
	_ = lo.Map[int, int]
)
