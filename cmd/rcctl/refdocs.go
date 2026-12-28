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

	"github.com/nekomeowww/rc/internal/rcctl"
	"github.com/nekomeowww/rc/pkg/refdoc"
	"github.com/nekomeowww/rc/pkg/refdoc/clidoc"
)

// NOTICE: the command tree of this binary is built in package main, which no
// other package can import. Built with the refdocs tag, the binary writes its
// CLI reference to the path in its first argument and exits before main runs:
//
//	go run -tags refdocs ./cmd/rcctl docs/content/en/reference/cli/rcctl.md
//
// `make docs-reference` runs it.
func init() { //nolint:gochecknoinits // It must run before main, which it replaces.
	if len(os.Args) != 2 {
		log.Fatal("usage: go run -tags refdocs ./cmd/rcctl OUTPUT")
	}

	err := clidoc.WriteFile(os.Args[1], clidoc.Page{
		Title:  "rcctl",
		Intro:  referenceIntro,
		Header: refdoc.Header("clidoc", "cmd/rcctl", "make docs-reference"),
		Roots: []*cobra.Command{
			rcctl.NewCommand(),
		},
	})
	if err != nil {
		log.Fatal(err)
	}

	os.Exit(0)
}

const referenceIntro = "`rcctl` is the command line client for rc. It runs on your machine and talks to the Kubernetes API with your kubeconfig. This page lists every command and flag."
