package fixtures

import (
	"context"
	"errors"
)

type counter interface {
	Add(ctx context.Context, n int64)
}

// Recorder records reconcile outcomes. A nil *Recorder disables metrics, so
// every method is safe to call on nil.
type Recorder struct {
	reconciles counter
}

func NewRecorder(c counter) *Recorder {
	return &Recorder{reconciles: c}
}

func (r *Recorder) RecordReconcile(ctx context.Context) {
	if r == nil {
		return
	}
	r.reconciles.Add(ctx, 1)
}

// Options is plain config: a nil pointer field means "unset".
type Options struct {
	Timeout *int
}

func timeoutOrDefault(o Options) int {
	if o.Timeout == nil {
		return 30
	}

	return *o.Timeout
}

type Pod struct{ Name string }

type podGetter interface {
	Get(ctx context.Context, name string) (*Pod, error)
}

// Results from another package or API may be nil.
func podName(ctx context.Context, g podGetter, name string) (string, error) {
	pod, err := g.Get(ctx, name)
	if err != nil {
		return "", err
	}
	if pod == nil {
		return "", errors.New("pod not found")
	}

	return pod.Name, nil
}

// Exported parameters come from any caller.
type Registry struct {
	handlers []func()
}

func (r *Registry) Register(h func()) error {
	if h == nil {
		return errors.New("handler is nil")
	}
	r.handlers = append(r.handlers, h)

	return nil
}

// Lazy initialization is a real nil state.
type lazy struct {
	index map[string]int
}

func (l *lazy) lookup(k string) int {
	if l.index == nil {
		l.index = make(map[string]int)
	}

	return l.index[k]
}
