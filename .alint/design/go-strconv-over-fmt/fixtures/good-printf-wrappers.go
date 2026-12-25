package fixtures

import "fmt"

type Observation struct{ Reason, Message string }

// Unhealthy is a printf-style condition helper, not a fmt function.
func Unhealthy(reason, format string, args ...any) Observation {
	return Observation{Reason: reason, Message: fmt.Sprintf(format, args...)}
}

func reportFailure(msg string) Observation {
	return Unhealthy("Failed", "%s", msg)
}

func hostPort(host string, port int) string {
	return host + fmt.Sprintf(":%d", port)
}

func podName(index int) string {
	return fmt.Sprintf("pod-%d", index)
}
