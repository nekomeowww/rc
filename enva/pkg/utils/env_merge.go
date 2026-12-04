package utils

import (
	"maps"
	"slices"
	"strings"
)

// MergeEnv returns environ, a list of KEY=VALUE entries as os.Environ and
// exec.Cmd.Env use, with the variables of env set: an entry whose key env
// sets gets env's value in place, and the variables environ does not hold
// are appended in name order, so the result is deterministic. environ is
// not modified.
func MergeEnv(environ []string, env map[string]string) []string {
	out := make([]string, 0, len(environ)+len(env))
	seen := make(map[string]struct{}, len(env))
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		v, ok := env[k]
		if !ok {
			out = append(out, kv)
			continue
		}
		out = append(out, k+"="+v)
		seen[k] = struct{}{}
	}
	for _, k := range slices.Sorted(maps.Keys(env)) {
		if _, ok := seen[k]; !ok {
			out = append(out, k+"="+env[k])
		}
	}

	return out
}

// LookupEnv returns the key, value, and presence of the first entry in
// environ (KEY=VALUE) whose key matches name case-insensitively, so Windows
// variables such as Path are found as PATH.
func LookupEnv(environ []string, name string) (string, string, bool) {
	for _, kv := range environ {
		k, v, _ := strings.Cut(kv, "=")
		if strings.EqualFold(k, name) {
			return k, v, true
		}
	}

	return "", "", false
}
