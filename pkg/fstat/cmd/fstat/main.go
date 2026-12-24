// Command fstat draws static relationships between Go functions and structs.
package main

import (
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/types"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/exp/collection/set"
	"golang.org/x/tools/go/packages"
	"golang.org/x/tools/go/types/typeutil"
)

func main() {
	root := flag.String("root", "", "start at a function, Type.Method or struct")
	depth := flag.Int("depth", -1, "maximum edges from -root (-1 follows all)")
	structs := flag.Bool("structs", true, "include struct declarations, methods and explicit type uses")
	markdown := flag.Bool("markdown", false, "write smaller Mermaid diagrams in Markdown for large graphs")

	flag.Parse()

	err := run(flag.Args(), *root, *depth, *structs, *markdown)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fstat:", err)
		os.Exit(1)
	}
}

func run(patterns []string, root string, depth int, structs, markdown bool) error {
	if depth < -1 || (root == "" && depth >= 0) {
		return errors.New("depth requires a root and must be -1 or greater")
	}
	if len(patterns) == 0 {
		patterns = []string{"."}
	}

	pkgs, err := packages.Load(&packages.Config{Mode: packages.LoadSyntax}, patterns...)
	if err != nil {
		return fmt.Errorf("load packages: %w", err)
	}
	if len(pkgs) == 0 {
		return errors.New("no packages matched")
	}
	if packages.PrintErrors(pkgs) > 0 {
		return errors.New("could not type-check selected packages")
	}

	graph := analyze(pkgs, structs)
	if root != "" {
		graph, err = graph.from(root, depth)
		if err != nil {
			return err
		}
	}

	labels := packageLabels(pkgs)

	var output string
	if markdown {
		output = graph.markdown(labels)
	} else {
		output = graph.mermaid(labels)
		if len(output) > 50000 || graph.edgeCount() > 500 {
			fmt.Fprintln(os.Stderr, "fstat: large diagram may exceed Mermaid limits. Use -markdown to split it into smaller diagrams.")
		}
	}

	_, err = fmt.Print(output)
	if err != nil {
		return fmt.Errorf("write graph: %w", err)
	}

	return nil
}

type relation string

const (
	call      relation = "-->"
	reference relation = "-. references .->"
	method    relation = "==>|method|"
	uses      relation = "-. uses .->"
)

type edge struct {
	to   string
	kind relation
}

type graph map[string]links

// Collect declarations first so calls across files and selected packages share
// the same identities. Instantiated generic methods refer to their origin.
func analyze(pkgs []*packages.Package, structs bool) graph {
	names := make(map[types.Object]string)

	type declaration struct {
		info   *types.Info
		object types.Object
		body   ast.Node
	}

	var declarations []declaration

	result := make(graph)
	for _, pkg := range pkgs {
		prefix := ""
		if len(pkgs) > 1 {
			prefix = pkg.PkgPath + "."
		}

		record := func(obj types.Object, name string, body ast.Node) {
			names[obj] = prefix + name
			result[prefix+name] = make(map[edge]bool)

			declarations = append(declarations, declaration{info: pkg.TypesInfo, object: obj, body: body})
		}
		for _, file := range pkg.Syntax {
			for _, decl := range file.Decls {
				switch d := decl.(type) {
				case *ast.FuncDecl:
					if d.Name.Name == "_" || d.Body == nil {
						continue
					}

					fn := pkg.TypesInfo.Defs[d.Name].(*types.Func)
					name := fn.Name()
					if recv := fn.Signature().Recv(); recv != nil {
						name = receiver(fn).Name() + "." + name
					} else if name == "init" {
						name += "@" + filepath.Base(pkg.Fset.Position(d.Pos()).String())
					}

					record(fn, name, d)
				case *ast.GenDecl:
					if !structs {
						continue
					}

					for _, spec := range d.Specs {
						t, ok := spec.(*ast.TypeSpec)
						if !ok || t.Assign.IsValid() || t.Name.Name == "_" {
							continue
						}
						if _, ok := t.Type.(*ast.StructType); ok {
							record(pkg.TypesInfo.Defs[t.Name], t.Name.Name, t.Type)
						}
					}
				}
			}
		}
	}

	for _, decl := range declarations {
		owner := decl.object
		from := names[owner]
		if fn, ok := owner.(*types.Func); ok && fn.Signature().Recv() != nil {
			if recv, ok := names[receiver(fn)]; ok {
				result[recv][edge{from, method}] = true
			}
		}

		result[from].inspect(decl.info, decl.body, names)
	}

	return result
}

func receiver(fn *types.Func) *types.TypeName {
	t := types.Unalias(fn.Signature().Recv().Type())
	if ptr, ok := t.(*types.Pointer); ok {
		t = types.Unalias(ptr.Elem())
	}

	return t.(*types.Named).Obj()
}

type links map[edge]bool

// References include callbacks passed to framework code. Closures belong to
// the enclosing declaration. Dynamic dispatch has no unique static target.
func (out links) inspect(info *types.Info, body ast.Node, names map[types.Object]string) {
	// The receiver already has a method edge. Counting it as a type use
	// would make every method reach all its siblings through the receiver.
	var recv *ast.FieldList
	if fn, ok := body.(*ast.FuncDecl); ok {
		recv = fn.Recv
	}

	direct := make(set.Set[*ast.Ident])
	ast.Inspect(body, func(n ast.Node) bool {
		if n == recv {
			return false
		}

		switch v := n.(type) {
		case *ast.CallExpr:
			if fn := typeutil.StaticCallee(info, v); fn != nil {
				if target, ok := names[fn]; ok {
					out[edge{target, call}] = true

					direct.Insert(calleeName(v.Fun))
				}
			}
		case *ast.Ident:
			if direct.Contains(v) {
				return true
			}

			obj := info.Uses[v]
			kind := uses
			if fn, ok := obj.(*types.Func); ok {
				obj = fn.Origin()
				kind = reference
			}
			if name, ok := names[obj]; ok {
				out[edge{name, kind}] = true
			}
		}

		return true
	})
}

func calleeName(expr ast.Expr) *ast.Ident {
	switch x := ast.Unparen(expr).(type) {
	case *ast.Ident:
		return x
	case *ast.SelectorExpr:
		return x.Sel
	case *ast.IndexExpr:
		return calleeName(x.X)
	case *ast.IndexListExpr:
		return calleeName(x.X)
	default:
		return nil
	}
}

func (g graph) from(root string, depth int) (graph, error) {
	if _, ok := g[root]; !ok {
		var matches []string
		for name := range g {
			if strings.HasSuffix(name, "."+root) {
				matches = append(matches, name)
			}
		}
		if len(matches) != 1 {
			return nil, fmt.Errorf("root %q matched %d declarations", root, len(matches))
		}

		root = matches[0]
	}

	result := graph{root: nil}

	level := []string{root}
	for len(level) > 0 && depth != 0 {
		var next []string
		for _, name := range level {
			result[name] = g[name]
			for e := range g[name] {
				if _, seen := result[e.to]; !seen {
					result[e.to] = nil
					next = append(next, e.to)
				}
			}
		}

		level = next
		depth--
	}

	return result, nil
}

func (g graph) edgeCount() int {
	count := 0
	for _, edges := range g {
		count += len(edges)
	}

	return count
}

// Use the loader's import paths so dots in package paths and receiver
// names cannot be confused. All parts of a report share the same aliases.
func packageLabels(pkgs []*packages.Package) []string {
	if len(pkgs) < 2 {
		return nil
	}

	paths := make([]string, 0, len(pkgs))
	for _, pkg := range pkgs {
		paths = append(paths, pkg.PkgPath)
	}

	slices.Sort(paths)

	return paths
}

func (g graph) mermaid(paths []string) string {
	var buf strings.Builder
	buf.WriteString("flowchart LR\n")

	ids := make(map[string]int)
	names := slices.Sorted(maps.Keys(g))

	used := make(set.Set[int])
	for i, name := range names {
		ids[name] = i
		for j, path := range paths {
			if suffix, ok := strings.CutPrefix(name, path+"."); ok {
				if !used.Contains(j) {
					fmt.Fprintf(&buf, "%%%% p%d = %s\n", j+1, path)
					used.Insert(j)
				}

				name = fmt.Sprintf("p%d.%s", j+1, suffix)

				break
			}
		}

		fmt.Fprintf(&buf, "  n%d[%q]\n", i, name)
	}

	for i, name := range names {
		lines := make([]string, 0, len(g[name]))
		for e := range g[name] {
			lines = append(lines, fmt.Sprintf("  n%d %s n%d\n", i, e.kind, ids[e.to]))
		}

		slices.Sort(lines)

		for _, line := range lines {
			buf.WriteString(line)
		}
	}

	return buf.String()
}

// Keep every edge in exactly one diagram. A declaration can appear again as
// the target of a different caller. Group by source to keep siblings together.
func (g graph) markdown(paths []string) string {
	var doc strings.Builder
	doc.WriteString("# Go relationships\n")

	for i, path := range paths {
		fmt.Fprintf(&doc, "\n- `p%d`   `%s`\n", i+1, path)
	}

	section := 0
	part := make(graph)
	count := 0
	size := 0
	flush := func() {
		if len(part) == 0 {
			return
		}

		section++
		fmt.Fprintf(&doc, "\n## Part %d\n\n```mermaid\n", section)
		doc.WriteString(part.mermaid(paths))
		doc.WriteString("```\n")

		part = make(graph)
		count = 0
		size = 0
	}
	// Bound both edge count and text. Charge for full names, node IDs, edge
	// labels and punctuation before rendering, including repeated targets.
	for _, name := range slices.Sorted(maps.Keys(g)) {
		targets := slices.SortedFunc(maps.Keys(g[name]), func(a, b edge) int {
			if a.to != b.to {
				return strings.Compare(a.to, b.to)
			}

			return strings.Compare(string(a.kind), string(b.kind))
		})
		if len(targets) == 0 {
			if size+len(name)+64 > 40000 {
				flush()
			}

			part[name] = nil
			size += len(name) + 64
		}

		for _, target := range targets {
			cost := len(name) + len(target.to) + 128
			if count >= 100 || size+cost > 40000 {
				flush()
			}
			if part[name] == nil {
				part[name] = make(links)
			}

			part[name][target] = true
			if _, ok := part[target.to]; !ok {
				part[target.to] = nil
			}

			count++
			size += cost
		}
	}

	flush()

	return doc.String()
}
