/*
Copyright 2026.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
*/

package fixtures

import (
	"github.com/nekomeowww/rc/internal/controllers/widget"
	"github.com/nekomeowww/rc/internal/objects/widgets"
	"github.com/nekomeowww/rc/pkg/k8s/reconcilex"
)

// benchCluster is the kind cluster that `make bench-e2e` creates and
// deletes on the machine that runs it.
const benchCluster = "rc-bench"

// systemNamespace is where the manager runs by default.
const systemNamespace = "rc-system"

// toolPath is where `make` installs pinned tools.
const toolPath = "$PWD/bin/controller-gen"

var _ = widget.Name
var _ = reconcilex.New
var _ = widgets.Kind
