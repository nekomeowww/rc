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

package module

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// ProbeClaims is the Prober of a Feature Module: it runs, in order, every
// Probe of probes that checks one of claims, and stops at the first that
// fails. The error says what the Runner makes of it: a
// *CapabilityMissingError whose Path is the failing claim (Unavailable,
// CapabilityMissing), an error wrapping ErrUnsupportedOS (Unavailable,
// UnsupportedOS), or any other error when a Probe could not tell (Failed,
// StartFailed). The Facts of the Probes that ran are merged, with attribute
// and flag names prefixed by the Probe name.
func ProbeClaims(ctx context.Context, host *Host, probes []Probe, claims ...Claim) (Facts, error) {
	facts := Facts{Attributes: make(map[string]string)}

	for _, probe := range probes {
		index := slices.IndexFunc(claims, func(claim Claim) bool { return slices.Contains(probe.Claims, claim) })
		if index < 0 {
			continue
		}

		claim := claims[index]

		if host.goos != "linux" {
			return facts, fmt.Errorf("%s: probe %s checks Linux kernel interfaces: %w", claim, probe.Name, ErrUnsupportedOS)
		}

		found, err := probe.check(ctx, host)
		mergeFacts(&facts, probe.Name, found)

		var missingErr *CapabilityMissingError

		switch {
		case err == nil:
		case errors.As(err, &missingErr):
			return facts, &CapabilityMissingError{Path: string(claim), Fact: missingErr.Fact}
		default:
			return facts, fmt.Errorf("%s: probe %s: %w", claim, probe.Name, err)
		}
	}

	return facts, nil
}

func mergeFacts(into *Facts, name ProbeName, facts Facts) {
	for _, flag := range facts.Flags {
		into.Flags = append(into.Flags, string(name)+"."+flag)
	}

	for key, value := range facts.Attributes {
		into.Attributes[string(name)+"."+key] = value
	}

	into.Instances = append(into.Instances, facts.Instances...)
}
