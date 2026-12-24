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

func ratio(f float64) string {
	return fmt.Sprintf("%.2f", f)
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
