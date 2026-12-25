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

package x86sim

import (
	"encoding/json"
	"errors"
	"fmt"
)

// runtimeListSchema is the only `x86sim runtime list --json` schema version
// ParseRuntimeList understands.
const runtimeListSchema = 1

// ErrUnsupportedSchema indicates x86sim printed JSON in a schema version this
// package does not understand.
var ErrUnsupportedSchema = errors.New("unsupported x86sim JSON schema")

// Runtime is one simulator runtime in the `x86sim runtime list --json` catalog.
//
// Source: no stable permalink exists for this format. The field names come
// from the output of `x86sim runtime list ios --json` in an x86sim device
// image, captured 2026-12-25, for example:
//
//	{"schema":1,"runtimes":[{"version":"27.2","build":"24B8117","name":"iOS 27.2 Simulator Runtime","gb":8.3,"platform":"ios","beta":false,"alt_of":"","downloaded":false}]}
//
// NOTICE: "downloaded" stays false while `x86sim runtime fetch` has not
// finished unpacking the runtime, even if runtimes/<runtime>/download/ holds
// a partial archive.
type Runtime struct {
	Version    string   `json:"version"`
	Build      string   `json:"build"`
	Name       string   `json:"name"`
	SizeGB     float64  `json:"gb"`
	Platform   Platform `json:"platform"`
	Beta       bool     `json:"beta"`
	AltOf      string   `json:"alt_of"` //nolint:tagliatelle // x86sim CLI wire field name
	Downloaded bool     `json:"downloaded"`
}

type runtimeList struct {
	Schema   int       `json:"schema"`
	Runtimes []Runtime `json:"runtimes"`
}

// ParseRuntimeList decodes `x86sim runtime list --json` output. Unknown fields
// are ignored. It returns ErrUnsupportedSchema when the schema is not 1.
func ParseRuntimeList(data []byte) ([]Runtime, error) {
	var list runtimeList

	err := json.Unmarshal(data, &list)
	if err != nil {
		return nil, fmt.Errorf("decode x86sim runtime list: %w", err)
	}

	if list.Schema != runtimeListSchema {
		return nil, fmt.Errorf("x86sim runtime list schema %d: %w", list.Schema, ErrUnsupportedSchema)
	}

	return list.Runtimes, nil
}
