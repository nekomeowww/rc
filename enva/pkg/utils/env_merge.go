package utils

import (
	"maps"
	"slices"
	"strings"

	"golang.org/x/exp/collection/set"
)

// MergeEnv returns environ, a list of KEY=VALUE entries as os.Environ and
// exec.Cmd.Env use, with the variables of env set: an entry whose key env
// sets gets env's value in place (preferring an exact key match and falling
// back to case-insensitive matching like LookupEnv so Windows variables such
// as Path are replaced by PATH without duplicating), and the variables
// environ does not hold are appended in name order, so the result is
// deterministic. environ is not modified.
func MergeEnv(environ []string, env map[string]string) []string {
	keys := slices.Sorted(maps.Keys(env))
	folded := make(map[string]string, len(env))

	for _, k := range keys {
		upper := strings.ToUpper(k)
		if _, exists := folded[upper]; !exists {
			folded[upper] = k
		}
	}

	out := make([]string, 0, len(environ)+len(env))
	seen := make(set.Set[string], len(env))

	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		matchedKey := k

		v, ok := env[k]
		if !ok {
			if ek, foldOK := folded[strings.ToUpper(k)]; foldOK {
				matchedKey = ek
				v = env[ek]
				ok = true
			}
		}

		if !ok {
			out = append(out, kv)
			continue
		}

		out = append(out, k+"="+v)

		seen.Insert(matchedKey)
	}

	for _, k := range keys {
		if !seen.Contains(k) {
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
