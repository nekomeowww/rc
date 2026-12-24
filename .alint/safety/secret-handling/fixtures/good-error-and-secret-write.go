package fixtures

import (
	"context"
	"fmt"
	"log/slog"
)

type GoodSecret struct {
	Name string
	Data map[string][]byte
}

type GoodStatus struct {
	Message         string
	TokenSecretName string
}

// storeToken writes a minted token into its Secret, the intended channel,
// and reports only the Secret name and API errors.
func storeToken(ctx context.Context, write func(*GoodSecret) error, mint func() ([]byte, error), status *GoodStatus) error {
	token, err := mint()
	if err != nil {
		return fmt.Errorf("mint agent token: %w", err)
	}

	secret := &GoodSecret{
		Name: "agent-token",
		Data: map[string][]byte{"token": token},
	}

	err = write(secret)
	if err != nil {
		slog.ErrorContext(ctx, "Could not write agent token Secret", "name", secret.Name, "error", err)
		status.Message = fmt.Sprintf("Could not write Secret %s: %v", secret.Name, err)

		return err
	}

	status.TokenSecretName = secret.Name

	return nil
}
