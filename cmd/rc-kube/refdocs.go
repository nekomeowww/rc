//go:build refdocs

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
	"log"
	"os"

	"github.com/spf13/cobra"

	"github.com/nekomeowww/rc/internal/common/podlayout"
	rcsupervisor "github.com/nekomeowww/rc/internal/rckube/supervisor"
	"github.com/nekomeowww/rc/pkg/refdoc"
	"github.com/nekomeowww/rc/pkg/refdoc/clidoc"
)

// NOTICE: the command tree of this binary is built in package main, which no
// other package can import. Built with the refdocs tag, the binary writes its
// CLI reference to the path in its first argument and exits before main runs:
//
//	go run -tags refdocs ./cmd/rc-kube docs/content/en/reference/cli/rc-kube.md
//
// `make docs-reference` runs it.
func init() { //nolint:gochecknoinits // It must run before main, which it replaces.
	if len(os.Args) != 2 {
		log.Fatal("usage: go run -tags refdocs ./cmd/rc-kube OUTPUT")
	}

	// NOTICE: the --endpoint flags default to the value of an
	// environment variable. Unset them so the page shows the built-in
	// default, not the environment of the machine that generates it.
	for _, name := range []string{
		rcsupervisor.EndpointVariable,
	} {
		_ = os.Unsetenv(name)
	}

	// The Pod layout depends on the GOOS rc-kube is built for, so its paths
	// are rendered as the placeholders that the intro explains.
	layout := podlayout.Current()

	root := NewCommand()

	err := clidoc.WriteFile(os.Args[1], clidoc.Page{
		Title:  root.Name(),
		Intro:  referenceIntro,
		Header: refdoc.Header("clidoc", "cmd/rc-kube", "make docs-reference"),
		Replacements: []clidoc.Replacement{
			{
				Old: layout.Endpoint,
				New: "<endpoint>",
			},
			{
				Old: layout.Run,
				New: "<run>",
			},
			{
				Old: layout.Workspace,
				New: "<workspace>",
			},
			{
				Old: layout.Home,
				New: "<home>",
			},
		},
		Roots: []*cobra.Command{
			// NOTICE: NewEnvaCommand builds the same tree as `rc-kube enva`,
			// so it is not rendered twice.
			root,
		},
	})
	if err != nil {
		log.Fatal(err)
	}

	os.Exit(0)
}

// Source: internal/common/podlayout/runtime_unix.go, runtime_darwin.go, and
// runtime_windows.go hold the per-GOOS layout that this table repeats.
const referenceIntro = "`rc-kube` is the in-Pod runtime daemon. rc injects it into every Workspace runtime Pod and runs it as the Pod's entry point; the manager and `rcctl` run its subcommands through Pod exec. You do not run it yourself. When the binary is started under the name `enva`, it runs the same commands as [`rc-kube enva`](#rc-kube-enva), which activate mounted Workspace environments inside the Pod.\n\n" +
	"Some defaults depend on the operating system of the Pod. They are shown with these placeholders:\n\n" +
	"| Placeholder | Linux | macOS | Windows |\n" +
	"| --- | --- | --- | --- |\n" +
	"| `<home>` | `/home/agent` | `/Volumes/My Shared Files/home` | `C:\\home\\agent` |\n" +
	"| `<workspace>` | `/workspace` | `<home>/workspace` | `C:\\workspace` |\n" +
	"| `<run>` | `/run/rc` | `<home>/.rc/run` | `C:\\run\\rc` |\n" +
	"| `<endpoint>` | `/run/rc/rc-kube.sock` | `<home>/.rc/run/rc-kube.sock` | `\\\\.\\pipe\\rc-kube` |"
