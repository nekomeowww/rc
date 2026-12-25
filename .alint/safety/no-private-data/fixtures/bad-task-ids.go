package fixtures

import "time"

// drainTimeout bounds how long a node drain waits.
// alint-expect: internal story ID from a private tracker
// Raised from 30s for US-42 after the drain test flaked.
const drainTimeout = 90 * time.Second

// alint-expect: internal ticket ID in a comment
// The retry below works around the timeout seen in ticket T9.
func retryDrain(drain func() error) error {
	err := drain()
	if err != nil {
		return drain()
	}

	return nil
}
