package fixtures

import (
	"context"
	"log/slog"
)

type GoodManagerConfig struct {
	DefaultImage string
	EnableDocker bool
}

// Transport/observability metadata in context is acceptable.
type traceIDKey struct{}

func WithTraceID(ctx context.Context, traceID string) context.Context {
	return context.WithValue(ctx, traceIDKey{}, traceID)
}

func TraceIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(traceIDKey{}).(string)
	return id
}

func resolveGoodImage(cfg GoodManagerConfig, requested string) string {
	if requested != "" {
		return requested
	}
	return cfg.DefaultImage
}

func ReconcileGoodWorkspace(ctx context.Context, cfg GoodManagerConfig, requestedImage string) string {
	slog.InfoContext(ctx, "Resolving workspace image", "traceID", TraceIDFromContext(ctx))
	return resolveGoodImage(cfg, requestedImage)
}
