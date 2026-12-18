package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
)

func TestAnalyze(t *testing.T) {
	t.Parallel()

	pkgs, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax}, "./testdata/sample")
	require.NoError(t, err)
	require.Len(t, pkgs, 1)
	require.Empty(t, pkgs[0].Errors)

	full := analyze(pkgs, true)
	assert.Equal(t, links{
		{"Box", uses}:             true,
		{"Other", uses}:           true,
		{"Other.Read", reference}: true,
		{"Box.Read", call}:        true,
		{"Start", call}:           true,
		{"generic", call}:         true,
		{"register", call}:        true,
	}, full["Start"])
	assert.Equal(t, links{{"Box.Read", method}: true}, full["Box"])
	assert.Empty(t, full["register"])
	assert.Empty(t, full["Box.Read"])

	calls := analyze(pkgs, false)
	assert.NotContains(t, calls, "Box")
	assert.Len(t, calls["Start"], 5)
	assert.Equal(t, calls.mermaid(nil), analyze(pkgs, false).mermaid(nil))
}

func TestGraph(t *testing.T) {
	t.Parallel()

	input := graph{
		"A.Run": {{"B.Run", reference}: true},
		"B.Run": {{"A.Run", call}: true},
	}
	_, err := input.from("Run", -1)
	require.ErrorContains(t, err, "matched 2")
	_, err = input.from("missing", -1)
	require.ErrorContains(t, err, "matched 0")
	first, err := input.from("A.Run", 1)
	require.NoError(t, err)
	assert.Equal(t, "flowchart LR\n  n0[\"A.Run\"]\n  n1[\"B.Run\"]\n  n0 -. references .-> n1\n", first.mermaid(nil))

	all, err := input.from("A.Run", -1)
	require.NoError(t, err)
	assert.Equal(t, input, all)
}

// ROOT CAUSE:
//
// Repeating the full import path on every declaration pushed the combined
// controller and object diagram past the renderer's 50,000 character limit.
// Package labels must stay distinct even when both packages share a name.
func TestMermaid(t *testing.T) {
	t.Parallel()

	input := graph{}

	paths := []string{
		"example.org/project/internal/controllers/workspaces",
		"example.org/project/internal/objects/workspaces/v1alpha1",
	}
	for _, pkg := range paths {
		for i := range 250 {
			name := fmt.Sprintf("%s.WorkspaceReconciler.reconcileStep%d", pkg, i)
			input[name] = links{{name, call}: true, {name, reference}: true}
		}
	}

	diagram := input.mermaid(paths)
	assert.Less(t, len(diagram), 50000)
	assert.Equal(t, 500, strings.Count(diagram, "[\""))
	assert.Equal(t, 500, strings.Count(diagram, "-->"))
	assert.Contains(t, diagram, "p1.WorkspaceReconciler.reconcileStep0")
	assert.Contains(t, diagram, "p2.WorkspaceReconciler.reconcileStep0")

	report := input.markdown(paths)
	assert.Equal(t, report, input.markdown(paths))
	assert.Equal(t, 10, strings.Count(report, "```mermaid"))
	assert.Equal(t, 500, strings.Count(report, "-->"))
	assert.Equal(t, 500, strings.Count(report, "-. references .->"))

	for _, block := range strings.Split(report, "```mermaid")[1:] {
		assert.Less(t, len(block), 50000)
		assert.Equal(t, 100, strings.Count(block, "-->")+strings.Count(block, "-. references .->"))
	}
}

func TestMarkdown(t *testing.T) {
	t.Parallel()

	input := graph{"Start": {}, "Alone": nil}
	for i := range 210 {
		name := fmt.Sprintf("Target%d", i)
		input["Start"][edge{name, call}] = true
		input[name] = nil
	}

	report := input.markdown(nil)
	assert.Contains(t, report, "Alone")
	assert.Equal(t, 210, strings.Count(report, "-->"))
	assert.Equal(t, 3, strings.Count(report, "[\"Start\"]"))
}
