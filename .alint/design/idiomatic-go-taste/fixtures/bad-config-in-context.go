package fixtures

import "context"

type ManagerConfig struct {
	DefaultImage string
	EnableDocker bool
}

// alint-expect: private context key used to smuggle business configuration
type managerConfigContextKey struct{}

// alint-expect: stores business configuration in context.Context via context.WithValue
func withManagerConfig(ctx context.Context, cfg ManagerConfig) context.Context {
	return context.WithValue(ctx, managerConfigContextKey{}, cfg)
}

func resolveImage(ctx context.Context, requested string) string {
	if requested != "" {
		return requested
	}
	// alint-expect: reads business configuration from ctx.Value instead of an explicit parameter
	if cfg, ok := ctx.Value(managerConfigContextKey{}).(ManagerConfig); ok {
		return cfg.DefaultImage
	}
	return "default:latest"
}

func ReconcileWorkspace(ctx context.Context, cfg ManagerConfig, requestedImage string) string {
	ctx = withManagerConfig(ctx, cfg)
	return resolveImage(ctx, requestedImage)
}
