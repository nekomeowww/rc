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
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/recorder"
	"sigs.k8s.io/yaml"
)

type stubManager struct {
	ctrl.Manager

	client client.Client
	scheme *runtime.Scheme
}

func (m *stubManager) GetClient() client.Client {
	return m.client
}

func (m *stubManager) GetAPIReader() client.Reader {
	return m.client
}

func (m *stubManager) GetScheme() *runtime.Scheme {
	return m.scheme
}

func (m *stubManager) GetEventRecorder(_ string) recorder.EventRecorder {
	return events.NewFakeRecorder(16)
}

func TestBuildControllerRegistrations(t *testing.T) {
	t.Parallel()

	t.Run("registers unique controller names without duplicates", func(t *testing.T) {
		t.Parallel()

		scheme := runtime.NewScheme()
		fakeClient := fake.NewClientBuilder().WithScheme(scheme).Build()

		regs := buildControllerRegistrations(controllerRegistrationDeps{
			mgr: &stubManager{
				client: fakeClient,
				scheme: scheme,
			},
			cfgRuntime: managerConfigRuntime{
				watchConfigMap: true,
			},
		})
		require.NotEmpty(t, regs)

		seen := make(map[string]int, len(regs))
		for _, reg := range regs {
			assert.NotEmpty(t, reg.Name)
			assert.NotNil(t, reg.Setup)
			seen[reg.Name]++
		}

		for name, count := range seen {
			assert.Equalf(t, 1, count, "controller registration %q appeared %d times", name, count)
		}

		assert.Equal(t, 1, seen["devices-devicedefinition"])
		assert.Equal(t, 1, seen["devices-device"])
		assert.Equal(t, 1, seen["devices-warmpool"])
	})
}

// ROOT CAUSE:
//
// Adding +kubebuilder:rbac markers regenerates config/rbac/role.yaml via
// `make manifests`, while charts/rc/templates/rbac.yaml is maintained
// separately for Helm installations. When snapshot.storage.k8s.io
// volumesnapshots permissions were added to config/rbac/role.yaml without
// updating charts/rc/templates/rbac.yaml, Helm-deployed manager Pods failed
// VolumeSnapshot informer list/watch with 403 Forbidden and blocked
// controller-runtime cache sync.
//
// This test compares the flattened permission set of the Kubebuilder-generated
// ClusterRole against the Helm chart manager ClusterRole so future RBAC marker
// changes fail CI if charts/rc/templates/rbac.yaml drifts.
func TestHelmManagerRBACSync(t *testing.T) {
	t.Parallel()

	repoRoot := filepath.Join("..", "..")
	kubebuilderPath := filepath.Join(repoRoot, "config", "rbac", "role.yaml")
	helmPath := filepath.Join(repoRoot, "charts", "rc", "templates", "rbac.yaml")

	kubebuilderRules := loadKubebuilderManagerRules(t, kubebuilderPath)
	helmRules := loadHelmManagerRules(t, helmPath)

	expected := flattenPolicyRules(kubebuilderRules)
	actual := flattenPolicyRules(helmRules)

	missing := diffSortedStrings(expected, actual)
	extra := diffSortedStrings(actual, expected)

	assert.Empty(t, missing, "charts/rc/templates/rbac.yaml is missing permissions present in config/rbac/role.yaml")
	assert.Empty(t, extra, "charts/rc/templates/rbac.yaml has extra permissions absent from config/rbac/role.yaml")
}

func loadKubebuilderManagerRules(t *testing.T, path string) []rbacv1.PolicyRule {
	t.Helper()

	raw, err := os.ReadFile(path)
	require.NoError(t, err)

	var role rbacv1.ClusterRole

	err = yaml.Unmarshal(raw, &role)
	require.NoError(t, err)
	require.Equal(t, "ClusterRole", role.Kind)
	require.Equal(t, "manager-role", role.Name)
	require.NotEmpty(t, role.Rules)

	return role.Rules
}

func loadHelmManagerRules(t *testing.T, path string) []rbacv1.PolicyRule {
	t.Helper()

	raw, err := os.ReadFile(path)
	require.NoError(t, err)

	rulesYAML := extractHelmManagerRulesYAML(t, string(raw))

	var doc struct {
		Rules []rbacv1.PolicyRule `json:"rules"`
	}

	err = yaml.Unmarshal([]byte(rulesYAML), &doc)
	require.NoError(t, err)
	require.NotEmpty(t, doc.Rules)

	return doc.Rules
}

func extractHelmManagerRulesYAML(t *testing.T, content string) string {
	t.Helper()

	normalized := strings.ReplaceAll(content, "\r\n", "\n")

	for doc := range strings.SplitSeq(normalized, "\n---\n") {
		if !strings.Contains(doc, "kind: ClusterRole") || !strings.Contains(doc, "-manager-role") {
			continue
		}

		lines := strings.Split(doc, "\n")
		rulesStart := -1

		for i, line := range lines {
			if strings.TrimSpace(line) == "rules:" {
				rulesStart = i
				break
			}
		}

		require.NotEqual(t, -1, rulesStart, "manager ClusterRole template must contain a rules: section")

		var ruleLines []string

		for _, line := range lines[rulesStart:] {
			trimmed := strings.TrimSpace(line)
			if trimmed == "---" || strings.HasPrefix(trimmed, "{{- end") || strings.HasPrefix(trimmed, "{{ end") {
				break
			}

			require.NotContains(t, line, "{{", "manager ClusterRole rules must stay static YAML without Go template directives")

			ruleLines = append(ruleLines, line)
		}

		return strings.Join(ruleLines, "\n")
	}

	t.Fatal("could not find manager-role ClusterRole document in charts/rc/templates/rbac.yaml")

	return ""
}

func flattenPolicyRules(rules []rbacv1.PolicyRule) []string {
	seen := make(map[string]struct{})

	for _, rule := range rules {
		for _, url := range rule.NonResourceURLs {
			for _, verb := range rule.Verbs {
				seen[fmt.Sprintf("nonResourceURL=%s verb=%s", url, verb)] = struct{}{}
			}
		}

		resourceNames := rule.ResourceNames
		if len(resourceNames) == 0 {
			resourceNames = []string{""}
		}

		for _, group := range rule.APIGroups {
			for _, resource := range rule.Resources {
				for _, resourceName := range resourceNames {
					for _, verb := range rule.Verbs {
						key := fmt.Sprintf("apiGroup=%q resource=%q verb=%q", group, resource, verb)
						if resourceName != "" {
							key = fmt.Sprintf("%s resourceName=%q", key, resourceName)
						}

						seen[key] = struct{}{}
					}
				}
			}
		}
	}

	out := make([]string, 0, len(seen))
	for entry := range seen {
		out = append(out, entry)
	}

	slices.Sort(out)

	return out
}

func diffSortedStrings(left, right []string) []string {
	rightSet := make(map[string]struct{}, len(right))
	for _, item := range right {
		rightSet[item] = struct{}{}
	}

	var diff []string

	for _, item := range left {
		if _, ok := rightSet[item]; !ok {
			diff = append(diff, item)
		}
	}

	return diff
}

// TestReconcileHooksWiring checks that every controller package that builds
// a reconcilex Reconciler takes the hooks runManager attaches to the manager,
// so no controller is left out of tracing and metering.
func TestReconcileHooksWiring(t *testing.T) {
	t.Parallel()

	builds := map[string]bool{}
	wired := map[string]bool{}

	root := filepath.Join("..", "..", "internal", "controllers")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}

		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		pkg := filepath.Dir(path)
		if strings.Contains(string(src), "reconcilex.New(") {
			builds[pkg] = true
		}

		if strings.Contains(string(src), "reconcilex.WithManagerHooks(mgr)") {
			wired[pkg] = true
		}

		return nil
	})
	require.NoError(t, err)
	require.NotEmpty(t, builds)

	for pkg := range builds {
		assert.True(t, wired[pkg], "%s builds a reconcilex Reconciler without reconcilex.WithManagerHooks(mgr)", pkg)
	}
}
