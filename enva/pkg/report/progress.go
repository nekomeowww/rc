package report

import (
	"context"
	"io"
	"log/slog"
	"time"
)

// ProgressEvent is one change in a build phase or step, written to the
// build container's log as one JSON line.
//
// Its fields follow the vertices of BuildKit's progress stream: Step is the
// vertex name, Status tells whether it started, is running, was cached,
// completed, or failed (Vertex.Started, Cached, Completed, and Error), and
// Current and Total count the bytes of a push (VertexStatus.Current and
// Total).
// Reference: https://github.com/moby/buildkit/blob/v0.29.0/client/graph.go#L10-L30
//
// NOTICE: BuildKit's progressui renders this stream for a terminal and needs
// buildkit/client and its console packages; the build Pod's log is not a
// terminal and is read by people and log collectors, so only the fields are
// borrowed.
type ProgressEvent struct {
	Phase    Phase
	Step     string
	Status   StepStatus
	Message  string
	Duration time.Duration
	Current  int64
	Total    int64
	Error    string
}

// Progress writes ProgressEvents as JSON log records, one per line, through
// log/slog. It is safe for concurrent use.
type Progress struct {
	logger *slog.Logger
}

// NewProgress returns a Progress writing to w, or one that discards the
// events when w is nil.
func NewProgress(w io.Writer) *Progress {
	if w == nil {
		w = io.Discard
	}

	return &Progress{
		logger: slog.New(slog.NewJSONHandler(w, nil)),
	}
}

// Emit writes ev as one record: its message, the time, and the fields ev
// sets. A failed step is logged at the error level.
func (p *Progress) Emit(ev ProgressEvent) {
	if p == nil {
		return
	}

	attrs := []slog.Attr{
		slog.String("phase", string(ev.Phase)),
	}
	if ev.Step != "" {
		attrs = append(attrs, slog.String("step", ev.Step))
	}

	attrs = append(attrs, slog.String("status", string(ev.Status)))
	if ev.Duration > 0 {
		attrs = append(attrs, slog.Int64("durationMs", ev.Duration.Milliseconds()))
	}

	if ev.Total > 0 {
		attrs = append(attrs, slog.Int64("current", ev.Current), slog.Int64("total", ev.Total))
	}

	level := slog.LevelInfo

	if ev.Error != "" {
		attrs = append(attrs, slog.String("error", ev.Error))
	}

	if ev.Status == StepStatusFailed {
		level = slog.LevelError
	}

	p.logger.LogAttrs(context.Background(), level, ev.Message, attrs...)
}
