package bench

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// AuditLog reads the API server audit log inside a Kind control plane node
// container, written by the policy in test/e2e/bench/audit-policy.yaml.
type AuditLog struct {
	docker string
	node   string
	path   string
}

// DefaultAuditLogPath is where test/e2e/bench/kind-audit.yaml writes the log.
const DefaultAuditLogPath = "/var/log/kubernetes/rc-bench-audit.log"

// NewAuditLog returns a reader for the audit log at path in the node
// container, read with the docker binary.
func NewAuditLog(docker, node, path string) *AuditLog {
	return &AuditLog{docker: docker, node: node, path: path}
}

// MeasureSize returns the current size of the audit log in bytes.
func (a *AuditLog) MeasureSize(ctx context.Context) (int64, error) {
	output, err := exec.CommandContext(ctx, a.docker, "exec", a.node, "stat", "-c", "%s", a.path).Output()
	if err != nil {
		return 0, fmt.Errorf("stat audit log in %s: %w", a.node, err)
	}

	size, err := strconv.ParseInt(strings.TrimSpace(string(output)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("parse audit log size %q: %w", output, err)
	}

	return size, nil
}

// ReadRange returns the audit events written between the byte offsets from
// and to.
func (a *AuditLog) ReadRange(ctx context.Context, from, to int64) ([]AuditEvent, error) {
	if to <= from {
		return nil, nil
	}

	script := fmt.Sprintf("tail -c +%d %q | head -c %d", from+1, a.path, to-from)

	output, err := exec.CommandContext(ctx, a.docker, "exec", a.node, "sh", "-c", script).Output()
	if err != nil {
		return nil, fmt.Errorf("read audit log in %s: %w", a.node, err)
	}

	return ParseAuditEvents(output), nil
}

// AuditEvent holds the fields of an audit.k8s.io/v1 Event that the benchmark
// counts.
// Reference: https://kubernetes.io/docs/reference/config-api/apiserver-audit.v1/#audit-k8s-io-v1-Event
type AuditEvent struct {
	AuditID   string `json:"auditID"`
	Stage     string `json:"stage"`
	Verb      string `json:"verb"`
	UserAgent string `json:"userAgent"`
	ObjectRef *struct {
		Resource    string `json:"resource"`
		Subresource string `json:"subresource"`
		APIGroup    string `json:"apiGroup"`
		Namespace   string `json:"namespace"`
		Name        string `json:"name"`
	} `json:"objectRef"`
	ResponseStatus *struct {
		Code int `json:"code"`
	} `json:"responseStatus"`
}

// Audit stages.
// Reference: https://kubernetes.io/docs/tasks/debug/debug-cluster/audit/#audit-policy
const (
	stageResponseStarted  = "ResponseStarted"
	stageResponseComplete = "ResponseComplete"
	stagePanic            = "Panic"
)

// ParseAuditEvents parses JSON lines and skips lines that are not complete
// events, such as a line cut at the edge of a byte range.
func ParseAuditEvents(raw []byte) []AuditEvent {
	var events []AuditEvent

	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	for scanner.Scan() {
		var event AuditEvent

		err := json.Unmarshal(scanner.Bytes(), &event)
		if err != nil || event.AuditID == "" {
			continue
		}

		events = append(events, event)
	}

	return events
}

// AuditCounts counts the manager's API server requests in a window.
type AuditCounts struct {
	Total   float64 `json:"total"`
	Reads   float64 `json:"reads"`
	Writes  float64 `json:"writes"`
	Watches float64 `json:"watches"`
	// Leases counts leader election traffic, which is constant per manager.
	Leases float64 `json:"leases"`
	// ByRequest counts requests by "verb resource[/subresource]".
	ByRequest map[string]float64 `json:"byRequest"`
	// ByUserAgent counts requests by the client's user agent.
	ByUserAgent map[string]float64 `json:"byUserAgent"`
	// Deletes counts delete requests by "resource/name", so a report can show
	// an object that the manager deleted more than once.
	Deletes map[string]float64 `json:"deletes,omitempty"`
}

// Add returns c plus other.
func (c AuditCounts) Add(other AuditCounts) AuditCounts {
	return AuditCounts{
		Total:       c.Total + other.Total,
		Reads:       c.Reads + other.Reads,
		Writes:      c.Writes + other.Writes,
		Watches:     c.Watches + other.Watches,
		Leases:      c.Leases + other.Leases,
		ByRequest:   addMaps(c.ByRequest, other.ByRequest),
		ByUserAgent: addMaps(c.ByUserAgent, other.ByUserAgent),
		Deletes:     addMaps(c.Deletes, other.Deletes),
	}
}

// CountAuditEvents counts each request once. A watch counts when its response
// starts, or when it fails before it starts; every other request counts when
// its response completes. Events are attributed to the window in which they
// were written, so no clock comparison between the host and the node is
// needed.
func CountAuditEvents(events []AuditEvent) AuditCounts {
	counts := AuditCounts{
		ByRequest:   make(map[string]float64),
		ByUserAgent: make(map[string]float64),
		Deletes:     make(map[string]float64),
	}

	for _, event := range events {
		if !countsRequest(event) {
			continue
		}

		resource := ""
		if event.ObjectRef != nil {
			resource = event.ObjectRef.Resource
			if event.ObjectRef.Subresource != "" {
				resource += "/" + event.ObjectRef.Subresource
			}
		}

		counts.Total++
		counts.ByRequest[strings.TrimSpace(event.Verb+" "+resource)]++
		counts.ByUserAgent[userAgentName(event.UserAgent)]++

		switch event.Verb {
		case "get", "list":
			counts.Reads++
		case "watch":
			counts.Watches++
		case "delete":
			counts.Writes++

			if event.ObjectRef != nil && event.ObjectRef.Name != "" {
				counts.Deletes[resource+"/"+event.ObjectRef.Name]++
			}
		default:
			counts.Writes++
		}

		if event.ObjectRef != nil && event.ObjectRef.Resource == "leases" {
			counts.Leases++
		}
	}

	return counts
}

func countsRequest(event AuditEvent) bool {
	if event.Stage == stagePanic {
		return true
	}

	if event.Verb == "watch" {
		if event.Stage == stageResponseStarted {
			return true
		}

		return event.Stage == stageResponseComplete && event.ResponseStatus != nil && event.ResponseStatus.Code >= 300
	}

	return event.Stage == stageResponseComplete
}

// userAgentName keeps the program name of a client-go user agent, such as
// "rc-manager" from "rc-manager/v0.0.0 (linux/arm64) kubernetes/$Format/controller".
func userAgentName(userAgent string) string {
	name, rest, _ := strings.Cut(userAgent, " ")
	name, _, _ = strings.Cut(name, "/")

	// client-go appends "/<component>" after "kubernetes/<commit>" when a
	// client sets one, such as "leader-election".
	if _, suffix, ok := strings.Cut(rest, ") "); ok {
		if parts := strings.SplitN(suffix, "/", 3); len(parts) == 3 && parts[2] != "" {
			return name + "/" + parts[2]
		}
	}

	return name
}
