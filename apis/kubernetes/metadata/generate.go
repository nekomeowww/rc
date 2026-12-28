//go:build ignore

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

	"github.com/nekomeowww/rc/pkg/metadatagen"
)

func main() {
	err := metadatagen.Write(metadatagen.Config{
		InputDir:       "../../metadata",
		Domain:         metadatagen.DefaultDomain,
		PackagePath:    "github.com/nekomeowww/rc/apis/kubernetes/metadata",
		PackageName:    "metadata",
		GoOutput:       "zz_generated.metadata.go",
		MarkdownOutput: "../../../docs/content/en/reference/labels-and-annotations.md",
	})
	if err != nil {
		log.Fatal(err)
	}
}
