package fixtures

import (
	"encoding/json"
	"time"
)

type tokenGrant struct {
	ExpiresAt time.Time `json:"expiresAt"`
}

// readGrant decodes the grant stored in the Secret. A time.Time field quotes
// the string it could not parse, so the error can carry Secret data.
func readGrant(secret *Secret, status *Status) {
	var grant tokenGrant
	err := json.Unmarshal(secret.Data["grant"], &grant)
	if err != nil {
		// alint-expect: copies a decode error of Secret data, which can quote the decoded value, into a status message
		status.Message = "Could not read the token grant: " + err.Error()
	}
}
