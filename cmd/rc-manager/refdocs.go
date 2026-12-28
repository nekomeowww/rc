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

	"github.com/nekomeowww/rc/pkg/refdoc"
	"github.com/nekomeowww/rc/pkg/refdoc/clidoc"
)

// NOTICE: the command tree of this binary is built in package main, which no
// other package can import. Built with the refdocs tag, the binary writes its
// CLI reference to the path in its first argument and exits before main runs:
//
//	go run -tags refdocs ./cmd/rc-manager docs/content/en/reference/cli/rc-manager.md
//
// `make docs-reference` runs it.
func init() { //nolint:gochecknoinits // It must run before main, which it replaces.
	if len(os.Args) != 2 {
		log.Fatal("usage: go run -tags refdocs ./cmd/rc-manager OUTPUT")
	}

	// NOTICE: --needy-controller-namespace and data-plane-gateway --spiffe-socket default to the value of an
	// environment variable. Unset them so the page shows the built-in
	// default, not the environment of the machine that generates it.
	for _, name := range []string{
		"POD_NAMESPACE",
		"SPIFFE_ENDPOINT_SOCKET",
	} {
		_ = os.Unsetenv(name)
	}

	err := clidoc.WriteFile(os.Args[1], clidoc.Page{
		Title:  "rc-manager",
		Intro:  referenceIntro,
		Header: refdoc.Header("clidoc", "cmd/rc-manager", "make docs-reference"),
		Roots: []*cobra.Command{
			newRootCommand(),
		},
	})
	if err != nil {
		log.Fatal(err)
	}

	os.Exit(0)
}

const referenceIntro = "`rc-manager` is the rc controller manager. The Helm chart runs it as `/manager` in the controller image, and `/manager data-plane-gateway` runs the optional Data Plane Gateway. This page lists every command and flag; most settings can also be set in the [manager configuration](../../configuration/manager-config.md)."
