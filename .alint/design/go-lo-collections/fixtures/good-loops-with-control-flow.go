package fixtures

import (
	"errors"
	"fmt"
	"slices"

	"github.com/samber/lo"
)

type Port struct {
	Name   string
	Number int
}

// Already uses lo.
func portNames(ports []Port) []string {
	return lo.Map(ports, func(p Port, _ int) string { return p.Name })
}

// Returns early with an error: the loop is clearer.
func validatePorts(ports []Port) error {
	for _, p := range ports {
		if p.Number <= 0 {
			return fmt.Errorf("port %+v is invalid", p)
		}
	}

	return nil
}

// Handles an error from each call.
func parseAll(raw []string, parse func(string) (Port, error)) ([]Port, error) {
	out := make([]Port, 0, len(raw))
	for _, r := range raw {
		p, err := parse(r)
		if err != nil {
			return nil, fmt.Errorf("parse port %q: %w", r, err)
		}
		out = append(out, p)
	}

	return out, nil
}

// Writes two outputs in one pass.
func splitPorts(ports []Port) (named, unnamed []Port) {
	for _, p := range ports {
		if p.Name == "" {
			unnamed = append(unnamed, p)
			continue
		}
		named = append(named, p)
	}

	return named, unnamed
}

// Stops at the first match and needs the index.
func firstFreeSlot(used []bool) (int, error) {
	for i, u := range used {
		if !u {
			return i, nil
		}
	}

	return 0, errors.New("no free slot")
}

// Already uses the standard library.
func hasPort(ports []Port, number int) bool {
	return slices.ContainsFunc(ports, func(p Port) bool { return p.Number == number })
}

// Calls a function for its effect on each element.
func checkAll(ports []Port, check func(Port)) {
	for _, p := range ports {
		check(p)
	}
}
