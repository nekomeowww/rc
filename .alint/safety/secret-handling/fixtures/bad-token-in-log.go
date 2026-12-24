package fixtures

import (
	"context"
	"log/slog"
)

type Secret struct{ Data map[string][]byte }

type Status struct{ Message string }

func rotateToken(ctx context.Context, secret *Secret, status *Status) {
	token := string(secret.Data["token"])

	// alint-expect: logs the token value read from the Secret data
	slog.InfoContext(ctx, "Rotated agent token", "token", token)

	// alint-expect: puts the token value into a status message
	status.Message = "Agent token is " + token
}
