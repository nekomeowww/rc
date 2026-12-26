package fixtures

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
)

type EnvSpec struct {
	Image string            `json:"image"`
	Env   map[string]string `json:"env"`
}

type Module interface {
	Ready(ctx context.Context) error
}

type Status struct{ Message string }

// printEnvSpec prints the user's EnvSpec for a dry run.
func printEnvSpec(spec *EnvSpec) error {
	data, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return err
	}

	_, err = os.Stdout.Write(data)

	return err
}

// recordModuleFailure copies a module's readiness error into status.
func recordModuleFailure(ctx context.Context, module Module, status *Status) {
	err := module.Ready(ctx)
	if err != nil {
		status.Message = "Module is not ready: " + err.Error()
	}
}

// tokenFileArgs passes the location of the token file, not its contents.
func tokenFileArgs(mountPath string) []string {
	return []string{"--token-file", mountPath + "/token"}
}

// decodeManifest logs a decode error of the devices manifest ConfigMap, which
// holds no secret values.
func decodeManifest(ctx context.Context, configMap map[string]string) {
	var manifest map[string]any

	err := json.Unmarshal([]byte(configMap["manifest.json"]), &manifest)
	if err != nil {
		slog.DebugContext(ctx, "Could not decode devices manifest", "error", err)
	}
}
