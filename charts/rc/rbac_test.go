//go:build integration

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

package chart

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

// ROOT CAUSE:
//
// The generated manager role gained Device permissions while the Helm manager
// and gateway roles did not. Check the rendered chart against those permissions
// so Helm installs can start Device informers and resolve Device proxy targets.
// Reference: https://github.com/nekomeowww/rc/pull/491
func TestDeviceRBAC(t *testing.T) {
	t.Parallel()

	asserts := assert.New(t)
	requires := require.New(t)

	cmd := exec.CommandContext(t.Context(), "helm", "template", "rc", ".", "--kube-version", "1.37.0", "--set", "dataPlaneGateway.enabled=true")
	rendered, err := cmd.CombinedOutput()
	requires.NoError(err, "%s", rendered)
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(rendered), 4096)
	roles := map[string]rbacv1.ClusterRole{}

	for {
		var role rbacv1.ClusterRole

		err := decoder.Decode(&role)
		if errors.Is(err, io.EOF) {
			break
		}

		requires.NoError(err)

		if role.Kind == "ClusterRole" {
			roles[role.Name] = role
		}
	}

	generated, err := os.ReadFile("../../config/rbac/role.yaml")
	requires.NoError(err)

	var manager rbacv1.ClusterRole
	requires.NoError(yaml.NewYAMLOrJSONDecoder(bytes.NewReader(generated), 4096).Decode(&manager))
	requires.Contains(roles, "rc-manager-role")

	for _, rule := range manager.Rules {
		if len(rule.APIGroups) == 1 && rule.APIGroups[0] == "devices.rc.ayaka.io" {
			asserts.Contains(roles["rc-manager-role"].Rules, rule, "Helm must match generated Device permissions")
		}
	}

	requires.Contains(roles, "rc-data-plane-gateway")
	asserts.Contains(roles["rc-data-plane-gateway"].Rules, rbacv1.PolicyRule{
		APIGroups: []string{"devices.rc.ayaka.io"},
		Resources: []string{"devices"},
		Verbs:     []string{"get", "list", "watch"},
	})
}
