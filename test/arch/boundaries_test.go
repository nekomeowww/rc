// Package arch_test enforces the import boundaries between the process zones
// of this module: the shared wire contract, the in-Pod rc-kube daemon, the
// Pod-side and manager-side data plane, the manager's Kubernetes rendering,
// the domain packages, and rcctl.
//
// Zones, rules, and exceptions are data. A violation that is not listed as an
// exception fails the test, and so does an exception that no longer matches
// any edge, so the exception list can only shrink.
package arch_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const modulePath = "github.com/nekomeowww/rc"

// NOTICE: build tags change import edges (for example oom_linux.go,
// mount_linux.go, transport_windows.go), so the graph is checked for every
// GOOS rc ships binaries for.
var goosList = []string{
	"linux",
	"darwin",
	"windows",
}

// NOTICE: the tags that select test-only files, so their imports are checked
// as test edges too.
const buildTags = "integration,e2e,e2e_kwok,ownershipgc"

type zone struct {
	Name string
	// Prefixes are module-relative package subtrees. The longest matching
	// prefix across all zones decides a package's zone.
	Prefixes []string
}

var zones = []zone{
	{
		// Wire contract shared by rc-manager, rc-kube, and rcctl: types,
		// constants, and pure encode/decode only.
		Name: "common",
		Prefixes: []string{
			"internal/common",
			"internal/runtime/native",
			"internal/lifecycle",
			"internal/execution",
			"internal/version",
		},
	},
	{
		// Everything rc-kube runs in the Pod.
		Name: "rckube",
		Prefixes: []string{
			"internal/rckube",
			"internal/runtime/rckube",
			"internal/runtime/osprocess",
			"internal/runtime/blockdev",
			"internal/services",
		},
	},
	{
		// Pod-side data plane servers.
		Name: "datad-pod",
		Prefixes: []string{
			"internal/datad",
		},
	},
	{
		// Manager-side Data Plane Gateway.
		Name: "datad-manager",
		Prefixes: []string{
			"internal/datad/gateway",
			"internal/datad/grpc",
		},
	},
	{
		// Manager-side (and rcctl) Kubernetes rendering that knows the rc wire
		// contract.
		Name: "k8s",
		Prefixes: []string{
			"internal/k8s",
			"internal/runtime/platform",
			"internal/podvolume",
		},
	},
	{
		Name: "domain",
		Prefixes: []string{
			"internal/controllers",
			"internal/objects",
			"internal/models",
			"internal/managerconfig",
			"internal/metrics",
			"internal/worktrees",
			"internal/repositoryaccess",
			"internal/storagearchive",
			"internal/needypod",
		},
	},
	{
		Name: "rcctl",
		Prefixes: []string{
			"internal/rcctl",
		},
	},
	{
		Name: "testutil",
		Prefixes: []string{
			"internal/testutil",
			"internal/controllers/repositories/repotest",
		},
	},
	{
		Name: "public",
		Prefixes: []string{
			"pkg",
			"apis",
		},
	},
	{
		Name: "cmd",
		Prefixes: []string{
			"cmd",
		},
	},
	{
		Name: "test",
		Prefixes: []string{
			"test",
		},
	},
}

// testOnlyZones may be imported from any test file.
var testOnlyZones = []string{
	"testutil",
	"test",
}

// rule constrains the direct imports of the packages in zone From (narrowed
// to the subtree Under when set). Allow, when set, lists the only module
// zones the packages may import. DenyZones and DenyImports list what they
// must not import. A DenyImports entry is an exact import path, or a subtree
// when it ends in "/...". Module paths are written module-relative.
type rule struct {
	ID          string
	Doc         string
	From        string
	Under       string
	Allow       []string
	DenyZones   []string
	DenyImports []string
}

var rules = []rule{
	{
		ID:    "P1",
		Doc:   "common is a leaf",
		From:  "common",
		Allow: []string{"common", "public"},
	},
	{
		ID:   "P2",
		Doc:  "common holds no process, network, or Kubernetes client logic",
		From: "common",
		DenyImports: []string{
			"os/exec",
			"net",
			"net/http",
			"k8s.io/client-go/...",
			"k8s.io/streaming/...",
			"sigs.k8s.io/controller-runtime/...",
			"google.golang.org/grpc/...",
		},
	},
	{
		ID:    "P3",
		Doc:   "rckube stays in the Pod and never imports the data plane servers built on it",
		From:  "rckube",
		Allow: []string{"common", "rckube", "public"},
	},
	{
		ID:    "P4",
		Doc:   "the Pod-side data plane builds only on common and rckube",
		From:  "datad-pod",
		Allow: []string{"common", "rckube", "datad-pod", "public"},
	},
	{
		ID:        "P5",
		Doc:       "the manager-side data plane does not link Pod-side code",
		From:      "datad-manager",
		DenyZones: []string{"rckube", "datad-pod"},
	},
	{
		ID:    "P6",
		Doc:   "k8s rendering builds only on the wire contract",
		From:  "k8s",
		Allow: []string{"common", "k8s", "public"},
	},
	{
		ID:        "P7",
		Doc:       "domain packages do not link Pod-side code, the gateway, or rcctl",
		From:      "domain",
		DenyZones: []string{"rckube", "datad-pod", "datad-manager", "rcctl"},
	},
	{
		ID:    "P7.objects",
		Doc:   "object packages do not import controllers or manager wiring",
		From:  "domain",
		Under: "internal/objects",
		DenyImports: []string{
			"internal/controllers/...",
			"sigs.k8s.io/controller-runtime/pkg/manager/...",
			"sigs.k8s.io/controller-runtime/pkg/builder/...",
			"sigs.k8s.io/controller-runtime/pkg/source/...",
			"sigs.k8s.io/controller-runtime/pkg/predicate/...",
		},
	},
	{
		ID:    "P7.models",
		Doc:   "model packages do not import controllers, objects, or sibling model packages",
		From:  "domain",
		Under: "internal/models",
		DenyImports: []string{
			"internal/controllers/...",
			"internal/objects/...",
			"internal/models/...",
		},
	},
	{
		// NOTICE: rcctl may import internal/objects/** on purpose: its
		// preflights, audit, and maintenance reuse the planners the
		// controllers run.
		ID:        "P8",
		Doc:       "rcctl does not link controllers, metrics, manager configuration, models, or Pod-side code",
		From:      "rcctl",
		DenyZones: []string{"rckube", "datad-pod", "datad-manager"},
		DenyImports: []string{
			"internal/controllers/...",
			"internal/metrics/...",
			"internal/managerconfig/...",
			"internal/models/...",
		},
	},
	{
		ID:    "P10",
		Doc:   "pkg and apis import nothing under internal",
		From:  "public",
		Allow: []string{"public"},
	},
}

// binaryRule constrains the full dependency closure of a main package.
type binaryRule struct {
	ID          string
	Doc         string
	Bin         string
	Allow       []string
	DenyZones   []string
	DenyImports []string
}

var binaryRules = []binaryRule{
	{
		ID:    "B1",
		Doc:   "rc-kube links only common, rckube, the Pod-side data plane, and public packages",
		Bin:   "cmd/rc-kube",
		Allow: []string{"common", "rckube", "datad-pod", "public", "cmd"},
	},
	{
		ID:        "B2",
		Doc:       "rc-manager does not link the in-Pod runtime, Pod-side servers, or rcctl",
		Bin:       "cmd/rc-manager",
		DenyZones: []string{"rckube", "datad-pod", "rcctl"},
	},
	{
		ID:        "B3",
		Doc:       "rcctl does not link controllers, Pod-side code, the gateway, or the AWS SDK",
		Bin:       "cmd/rcctl",
		DenyZones: []string{"rckube", "datad-pod", "datad-manager"},
		DenyImports: []string{
			"internal/controllers/...",
			"internal/storagearchive/s3archive/...",
			"pkg/aws/...",
			"github.com/aws/aws-sdk-go-v2/...",
		},
	},
	{
		ID:          "B4",
		Doc:         "rc-kube does not link Pod exec clients",
		Bin:         "cmd/rc-kube",
		DenyImports: []string{"k8s.io/client-go/tools/remotecommand/..."},
	},
}

// exception allows one known edge. From and To are module-relative package
// paths (From is the main package for binary rules); To may be an external
// import path. TestOnly exceptions match edges that only test files add.
type exception struct {
	Rule     string
	From     string
	To       string
	TestOnly bool
	Reason   string
}

var exceptions = []exception{
	{
		Rule:   "P2",
		From:   "internal/execution",
		To:     "net/http",
		Reason: "kube_runtime.go is the Pod exec client and still lives with the process wire contract",
	},
	{
		Rule:   "P2",
		From:   "internal/execution",
		To:     "k8s.io/client-go/kubernetes",
		Reason: "kube_runtime.go is the Pod exec client and still lives with the process wire contract",
	},
	{
		Rule:   "P2",
		From:   "internal/execution",
		To:     "k8s.io/client-go/kubernetes/scheme",
		Reason: "kube_runtime.go is the Pod exec client and still lives with the process wire contract",
	},
	{
		Rule:   "P2",
		From:   "internal/execution",
		To:     "k8s.io/client-go/rest",
		Reason: "kube_runtime.go is the Pod exec client and still lives with the process wire contract",
	},
	{
		Rule:   "P2",
		From:   "internal/execution",
		To:     "k8s.io/client-go/tools/remotecommand",
		Reason: "kube_runtime.go is the Pod exec client and still lives with the process wire contract",
	},
	{
		Rule:   "P2",
		From:   "internal/execution",
		To:     "k8s.io/streaming/pkg/httpstream",
		Reason: "kube_runtime.go is the Pod exec client and still lives with the process wire contract",
	},
	{
		Rule:   "B4",
		From:   "cmd/rc-kube",
		To:     "k8s.io/client-go/tools/remotecommand",
		Reason: "rc-kube links the Pod exec client through internal/execution until it moves out of the wire contract",
	},
	{
		Rule:   "P2",
		From:   "internal/lifecycle",
		To:     "os/exec",
		Reason: "lifecycle.Run executes actions in the Pod and still lives with the lifecycle wire contract",
	},
	{
		Rule:   "P4",
		From:   "internal/datad/sandbox/device",
		To:     "internal/datad/grpc/clients/devicesv1",
		Reason: "the device server reads the lifecycle port constant from the manager-side gRPC client",
	},
	{
		Rule:   "P7",
		From:   "internal/objects/devices",
		To:     "internal/datad/grpc/clients/devicesv1",
		Reason: "the device Pod spec reads the lifecycle port constant from the manager-side gRPC client",
	},
	{
		Rule:   "P7",
		From:   "internal/controllers/devices/device",
		To:     "internal/datad/grpc/clients/devicesv1",
		Reason: "the device lifecycle gRPC client still lives under internal/datad",
	},
	{
		Rule:   "B1",
		From:   "cmd/rc-kube",
		To:     "internal/datad/grpc/clients/devicesv1",
		Reason: "the device server links the gRPC client only for the lifecycle port constant",
	},
	{
		Rule:   "B1",
		From:   "cmd/rc-kube",
		To:     "internal/datad/grpc/interceptors",
		Reason: "the device server links the gRPC client only for the lifecycle port constant",
	},
	{
		Rule:   "B3",
		From:   "cmd/rcctl",
		To:     "internal/datad/grpc/clients/devicesv1",
		Reason: "objects/devices links the gRPC client only for the lifecycle port constant",
	},
	{
		Rule:   "B3",
		From:   "cmd/rcctl",
		To:     "internal/datad/grpc/interceptors",
		Reason: "objects/devices links the gRPC client only for the lifecycle port constant",
	},
	{
		Rule:   "P8",
		From:   "internal/rcctl/audit",
		To:     "internal/managerconfig",
		Reason: "the maintenance audit evaluates the manager configuration offline",
	},
	{
		Rule:   "P8",
		From:   "internal/rcctl/commands/maintenance",
		To:     "internal/managerconfig",
		Reason: "maintenance commands load the manager configuration the audit evaluates",
	},
	{
		Rule:   "P8",
		From:   "internal/rcctl/workspaces",
		To:     "internal/models/workspaces",
		Reason: "the Workspace client reuses the stateless Workspace getters the controllers use",
	},
	{
		Rule:     "P5",
		From:     "internal/datad/gateway",
		To:       "internal/runtime/rckube",
		TestOnly: true,
		Reason:   "in-process gateway end-to-end tests start a real Supervisor",
	},
	{
		Rule:     "P5",
		From:     "internal/datad/gateway",
		To:       "internal/datad/sandbox/protocol/envd/connectrpc",
		TestOnly: true,
		Reason:   "in-process gateway end-to-end tests serve envd behind the gateway",
	},
	{
		Rule:     "P5",
		From:     "internal/datad/gateway",
		To:       "internal/datad/sandbox/protocol/execd/http",
		TestOnly: true,
		Reason:   "in-process gateway end-to-end tests serve execd behind the gateway",
	},
	{
		Rule:     "P5",
		From:     "internal/datad/gateway",
		To:       "internal/datad/sandbox/protocol/ssh",
		TestOnly: true,
		Reason:   "in-process gateway end-to-end tests serve SSH behind the gateway",
	},
	{
		Rule:     "P7",
		From:     "internal/controllers/workspaces/workspace",
		To:       "internal/datad/gateway",
		TestOnly: true,
		Reason:   "Workspace controller tests read the access token Secret key the gateway owns",
	},
}

// goPackage holds the go list -json fields the checks read.
type goPackage struct {
	ImportPath   string        `json:"ImportPath"`
	Module       *goListModule `json:"Module"`
	Imports      []string      `json:"Imports"`
	TestImports  []string      `json:"TestImports"`
	XTestImports []string      `json:"XTestImports"`
	Deps         []string      `json:"Deps"`
}

type goListModule struct {
	Path string `json:"Path"`
}

type violation struct {
	Rule     string
	From     string
	To       string
	TestOnly bool
	GOOS     []string
	Chain    string
}

func (v violation) key() string {
	return fmt.Sprintf("%s %s -> %s test=%t", v.Rule, v.From, v.To, v.TestOnly)
}

func (e exception) key() string {
	return fmt.Sprintf("%s %s -> %s test=%t", e.Rule, e.From, e.To, e.TestOnly)
}

func TestImportBoundaries(t *testing.T) {
	t.Parallel()

	root := moduleRoot(t)
	found := map[string]*violation{}

	for _, goos := range goosList {
		pkgs := listPackages(t, root, goos)
		for _, v := range checkPackages(t, goos, pkgs) {
			if prev, ok := found[v.key()]; ok {
				prev.GOOS = append(prev.GOOS, goos)
				continue
			}

			v.GOOS = []string{goos}
			found[v.key()] = &v
		}
	}

	allowed := map[string]bool{}

	for _, e := range exceptions {
		assert.NotEmptyf(t, e.Reason, "exception %s has no reason", e.key())
		assert.Truef(t, ruleExists(e.Rule), "exception %s names an unknown rule", e.key())
		assert.Falsef(t, allowed[e.key()], "exception %s is listed twice", e.key())
		allowed[e.key()] = true
	}

	keys := make([]string, 0, len(found))
	for k := range found {
		keys = append(keys, k)
	}

	slices.Sort(keys)

	for _, k := range keys {
		v := found[k]
		if allowed[k] {
			continue
		}

		msg := fmt.Sprintf("%s violation: %s imports %s (GOOS=%s, test=%t): %s",
			v.Rule, v.From, v.To, strings.Join(v.GOOS, ","), v.TestOnly, ruleDoc(v.Rule))
		if v.Chain != "" {
			msg += "\n  chain: " + v.Chain
		}

		t.Error(msg)
	}

	for _, e := range exceptions {
		assert.Containsf(t, found, e.key(),
			"stale exception %s: the edge no longer exists, remove it from the exceptions list", e.key())
	}
}

func checkPackages(t *testing.T, goos string, pkgs map[string]*goPackage) []violation {
	t.Helper()

	var out []violation

	for path, pkg := range pkgs {
		if !isModulePackage(pkg) {
			continue
		}

		rel := relative(path)

		from, ok := zoneOf(rel)
		if !assert.Truef(t, ok, "package %s has no zone (GOOS=%s): add its prefix to a zone in test/arch", rel, goos) {
			continue
		}

		out = append(out, checkImports(rel, from, pkg.Imports, false)...)

		testImports := slices.Concat(pkg.TestImports, pkg.XTestImports)
		testImports = slices.DeleteFunc(testImports, func(imp string) bool {
			return imp == path || slices.Contains(pkg.Imports, imp)
		})
		slices.Sort(testImports)
		testImports = slices.Compact(testImports)
		out = append(out, checkImports(rel, from, testImports, true)...)
	}

	for _, br := range binaryRules {
		bin, ok := pkgs[modulePath+"/"+br.Bin]
		require.Truef(t, ok, "binary %s is not in the package graph (GOOS=%s)", br.Bin, goos)

		for _, dep := range bin.Deps {
			to, isModule := dep, false
			if pkg, ok := pkgs[dep]; ok && isModulePackage(pkg) {
				to, isModule = relative(dep), true
			}

			if !violates(to, isModule, br.Allow, br.DenyZones, br.DenyImports, false) {
				continue
			}

			out = append(out, violation{
				Rule:  br.ID,
				From:  br.Bin,
				To:    to,
				Chain: shortestChain(pkgs, modulePath+"/"+br.Bin, dep),
			})
		}
	}

	return out
}

func checkImports(from, fromZone string, imports []string, testOnly bool) []violation {
	var out []violation

	for _, r := range rules {
		if r.From != fromZone || (r.Under != "" && !underPrefix(from, r.Under)) {
			continue
		}

		for _, imp := range imports {
			to, isModule := imp, false
			if strings.HasPrefix(imp, modulePath+"/") {
				to, isModule = relative(imp), true
			}

			if !violates(to, isModule, r.Allow, r.DenyZones, r.DenyImports, testOnly) {
				continue
			}

			out = append(out, violation{
				Rule:     r.ID,
				From:     from,
				To:       to,
				TestOnly: testOnly,
			})
		}
	}

	// Only test files may import the shared test fixtures.
	if testOnly || slices.Contains(testOnlyZones, fromZone) {
		return out
	}

	for _, imp := range imports {
		if !strings.HasPrefix(imp, modulePath+"/") {
			continue
		}

		if z, ok := zoneOf(relative(imp)); ok && slices.Contains(testOnlyZones, z) {
			out = append(out, violation{
				Rule: "P9",
				From: from,
				To:   relative(imp),
			})
		}
	}

	return out
}

// violates reports whether an import of to breaks a rule. Module packages are
// passed module-relative; anything else is an external or standard import.
func violates(to string, isModule bool, allow, denyZones, denyImports []string, testOnly bool) bool {
	for _, d := range denyImports {
		if matchImport(to, d) {
			return true
		}
	}

	if !isModule {
		return false
	}

	z, ok := zoneOf(to)
	if !ok {
		return false
	}

	if testOnly && slices.Contains(testOnlyZones, z) {
		return false
	}

	if slices.Contains(denyZones, z) {
		return true
	}

	return allow != nil && !slices.Contains(allow, z)
}

func matchImport(path, pattern string) bool {
	if prefix, ok := strings.CutSuffix(pattern, "/..."); ok {
		return underPrefix(path, prefix)
	}

	return path == pattern
}

func underPrefix(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// zoneOf returns the zone of a module-relative package path. External and
// standard library paths have no zone.
func zoneOf(rel string) (string, bool) {
	best, bestLen := "", -1

	for _, z := range zones {
		for _, p := range z.Prefixes {
			if underPrefix(rel, p) && len(p) > bestLen {
				best, bestLen = z.Name, len(p)
			}
		}
	}

	return best, bestLen >= 0
}

func relative(path string) string {
	return strings.TrimPrefix(path, modulePath+"/")
}

func isModulePackage(pkg *goPackage) bool {
	return pkg.Module != nil && pkg.Module.Path == modulePath
}

func ruleExists(id string) bool {
	return ruleDoc(id) != ""
}

func ruleDoc(id string) string {
	if id == "P9" {
		return "only test files import the shared test fixtures"
	}

	for _, r := range rules {
		if r.ID == id {
			return r.Doc
		}
	}

	for _, r := range binaryRules {
		if r.ID == id {
			return r.Doc
		}
	}

	return ""
}

// shortestChain finds the shortest non-test import chain from a main package
// to one of its dependencies, so a binary rule failure names the edge to cut.
func shortestChain(pkgs map[string]*goPackage, from, to string) string {
	prev := map[string]string{from: ""}
	queue := []string{from}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		if cur == to {
			var chain []string
			for p := to; p != ""; p = prev[p] {
				chain = append(chain, relative(p))
			}

			slices.Reverse(chain)

			return strings.Join(chain, " -> ")
		}

		pkg, ok := pkgs[cur]
		if !ok {
			continue
		}

		for _, imp := range pkg.Imports {
			if _, seen := prev[imp]; !seen {
				prev[imp] = cur
				queue = append(queue, imp)
			}
		}
	}

	return ""
}

func moduleRoot(t *testing.T) string {
	t.Helper()

	out, err := exec.CommandContext(t.Context(), "go", "env", "GOMOD").Output()
	require.NoError(t, err)

	gomod := strings.TrimSpace(string(out))
	require.NotEmpty(t, gomod)

	return filepath.Dir(gomod)
}

func listPackages(t *testing.T, root, goos string) map[string]*goPackage {
	t.Helper()

	cmd := exec.CommandContext(t.Context(), "go", "list", "-e", "-deps",
		"-tags="+buildTags,
		"-json=ImportPath,Module,Imports,TestImports,XTestImports,Deps",
		"./...")
	cmd.Dir = root

	cmd.Env = append(os.Environ(), "GOOS="+goos)

	var stderr bytes.Buffer

	cmd.Stderr = &stderr

	out, err := cmd.Output()
	require.NoErrorf(t, err, "go list (GOOS=%s): %s", goos, stderr.String())

	pkgs := map[string]*goPackage{}
	dec := json.NewDecoder(bytes.NewReader(out))

	for {
		var pkg goPackage

		err := dec.Decode(&pkg)
		if errors.Is(err, io.EOF) {
			break
		}

		require.NoError(t, err)

		pkgs[pkg.ImportPath] = &pkg
	}

	return pkgs
}
