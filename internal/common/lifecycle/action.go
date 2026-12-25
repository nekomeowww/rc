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

// Package lifecycle defines the wire form of ordered Workspace runtime
// lifecycle actions: the Action type and its Pod command argument encoding.
package lifecycle

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
)

const DefaultWorkingDirectory = "/workspace"

// Action is the runtime representation of one exact argv or shell script.
type Action struct {
	Command          []string `json:"command,omitempty"`
	Script           string   `json:"script,omitempty"`
	WorkingDirectory string   `json:"workingDirectory,omitempty"`
}

// Encode serializes actions into one argument safe for a Pod command.
func Encode(actions []Action) (string, error) {
	data, err := json.Marshal(actions)
	if err != nil {
		return "", fmt.Errorf("marshal lifecycle actions: %w", err)
	}

	return base64.RawURLEncoding.EncodeToString(data), nil
}

// Decode restores actions encoded by Encode.
func Decode(encoded string) ([]Action, error) {
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return nil, fmt.Errorf("decode lifecycle actions: %w", err)
	}

	actions := make([]Action, 0)

	err = json.Unmarshal(data, &actions)
	if err != nil {
		return nil, fmt.Errorf("unmarshal lifecycle actions: %w", err)
	}

	return actions, nil
}
