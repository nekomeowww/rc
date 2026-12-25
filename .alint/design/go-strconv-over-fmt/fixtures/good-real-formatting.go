package fixtures

import (
	"errors"
	"fmt"
	"strconv"
	"time"
)

type Phase string

type spec struct {
	Replicas int
	Image    string
}

func wrapGet(name string, err error) error {
	return fmt.Errorf("get %s: %w", name, err)
}

func describe(s spec) string {
	return fmt.Sprintf("spec %+v", s)
}

func digestPrefix(sum []byte) string {
	return fmt.Sprintf("%x", sum[:6])
}

func padded(n int) string {
	return fmt.Sprintf("%05d", n)
}

func phaseMessage(p Phase, d time.Duration) string {
	return fmt.Sprintf("phase %s after %v", p, d)
}

func already(prefix string, i int) string {
	return prefix + "-" + strconv.Itoa(i)
}

var errEmpty = errors.New("name must not be empty")

func describeErr(err error) string {
	return fmt.Sprintf("failed: %s", err)
}

func podName(prefix string, ordinal int) string {
	return fmt.Sprintf("%s-%d", prefix, ordinal)
}

func quotedRef(name string) string {
	return fmt.Sprintf("ref %q", name)
}

func conflictError(kind, name string) error {
	return fmt.Errorf("%s %s already exists", kind, name)
}

func imageRef(registry, repo, tag string) string {
	return fmt.Sprintf("%s/%s:%s", registry, repo, tag)
}

func ordinalLabel(i int) string {
	return fmt.Sprintf("replica-%d", i)
}

func conflictMessage(owner, credName, mountPath string) string {
	return fmt.Sprintf("Credentials %s and %s project to the same path %s", owner, credName, mountPath)
}

func missingKey(owner, secret, key string) string {
	return fmt.Sprintf("Referenced %s Secret %s has no key %s", owner, secret, key)
}

type platform struct{ name string }

func (p platform) OS() string { return p.name }

func osMismatch(env string, p platform, os string) string {
	return fmt.Sprintf("WorkspaceEnvironment %s is for %s, but the Workspace runs %s", env, p.OS(), os)
}

func unknownMaterialization(name, materialization string) error {
	return fmt.Errorf("WorkspaceEnvironment %s has unknown materialization %q", name, materialization)
}

func pinOverlay(name string, err error) error {
	return fmt.Errorf("overlay %s: %w", name, err)
}
