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

// Command cfvalgen writes typed configuration resolvers for the current package.
package main

import (
	"flag"
	"log"
	"os"

	"github.com/nekomeowww/rc/pkg/cfval/cfvalgen"
)

func main() {
	var config cfvalgen.Config
	flag.StringVar(&config.Type, "type", "", "root configuration type")
	flag.BoolVar(&config.EmptyStringsInherit, "empty-strings-inherit", false, "treat empty strings as omitted")
	flag.Parse()

	src, err := cfvalgen.Generate(config)
	if err != nil {
		log.Fatal(err)
	}

	err = os.WriteFile("zz_generated.cfval.go", src, 0o644)
	if err != nil {
		log.Fatal(err)
	}
}
