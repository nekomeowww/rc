# fstat

Draw a Mermaid graph of Go functions, methods and structs in the packages you select. Start with a short path from a known function.

```sh
go run ./pkg/fstat/cmd/fstat -structs=false -root WorkspaceReconciler.Reconcile -depth 3 ./internal/controllers/workspaces
```

To follow calls into object planning, select both packages.

```sh
go run ./pkg/fstat/cmd/fstat -structs=false -root WorkspaceReconciler.reconcileWorkspace -depth 2 \
  ./internal/controllers/workspaces ./internal/objects/workspaces/v1alpha1
```

With no package arguments, the command reads the current package. It uses the active Go build configuration and excludes test files. Redirect stdout to a `.mmd` file or put it inside a Mermaid code block.

| Edge | Meaning |
| --- | --- |
| Solid arrow | Go resolves a direct call to the destination, including a generic instantiation. |
| Dashed reference | Code uses a named function as a value, for example to register a callback. |
| Thick method arrow | The struct declares the method. |
| Dashed type use | A signature, body or field explicitly names the struct. |

Use `-root` with a declaration name, a receiver and method, or a unique suffix of the qualified name. Use `-depth 0` for the root alone or omit depth to follow all reachable edges. Use `-structs=false` to follow calls and function references only.

The [analyzer](cmd/fstat/main.go) uses Go syntax and type information. It groups closures with their enclosing declaration and merges repeated edges. It cannot determine the runtime order of calls, which interface implementation runs, or whether a callback executes. Calls into unselected packages are omitted. The [tests](cmd/fstat/main_test.go) cover generic calls, method identity, references, recursion and depth limits.

## Large graphs

Use `-markdown` to write a Markdown report with multiple Mermaid blocks. Each block contains at most 100 edges. A declaration can appear in several blocks so each relationship has both endpoints. The report includes a key for the package aliases used across all blocks.

```sh
go run ./pkg/fstat/cmd/fstat -markdown \
  ./internal/controllers/workspaces ./internal/objects/workspaces/v1alpha1 \
  > workspaces-with-objects.md
```

Open the report in a Markdown viewer with Mermaid support. In a Mermaid-only editor, paste one block at a time without its Markdown fences. For a single diagram, narrow the graph with `-root` and `-depth`. The default output keeps the entire selected graph in one diagram and warns on stderr when it exceeds 50,000 bytes or 500 edges.
