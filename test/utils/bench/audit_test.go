package bench

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCountAuditEvents(t *testing.T) {
	t.Parallel()

	raw := []byte(`{"auditID":"a","stage":"ResponseComplete","verb":"get","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"pods"},"responseStatus":{"code":200}}
{"auditID":"b","stage":"ResponseStarted","verb":"watch","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"workspaces"},"responseStatus":{"code":200}}
{"auditID":"b","stage":"ResponseComplete","verb":"watch","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"workspaces"},"responseStatus":{"code":200}}
{"auditID":"c","stage":"ResponseComplete","verb":"watch","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"pods"},"responseStatus":{"code":410}}
{"auditID":"d","stage":"ResponseComplete","verb":"update","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format/leader-election","objectRef":{"resource":"leases","apiGroup":"coordination.k8s.io"},"responseStatus":{"code":200}}
{"auditID":"e","stage":"ResponseComplete","verb":"patch","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"workspaces","subresource":"status"},"responseStatus":{"code":200}}
{"auditID":"g","stage":"ResponseComplete","verb":"delete","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"pods","namespace":"ns","name":"ws-a"},"responseStatus":{"code":200}}
{"auditID":"h","stage":"ResponseComplete","verb":"delete","userAgent":"manager/v0.0.0 (linux/arm64) kubernetes/$Format","objectRef":{"resource":"pods","namespace":"ns","name":"ws-a"},"responseStatus":{"code":200}}
{"auditID":"f","stage":"Response
`)

	counts := CountAuditEvents(ParseAuditEvents(raw))

	t.Run("counts each request once", func(t *testing.T) {
		t.Parallel()

		assert.InDelta(t, 7, counts.Total, 0)
		assert.InDelta(t, 1, counts.Reads, 0)
		assert.InDelta(t, 2, counts.Watches, 0, "a started watch and a failed watch")
		assert.InDelta(t, 4, counts.Writes, 0)
		assert.InDelta(t, 1, counts.Leases, 0)
	})

	t.Run("keys requests by verb and subresource", func(t *testing.T) {
		t.Parallel()

		assert.InDelta(t, 1, counts.ByRequest["patch workspaces/status"], 0)
		assert.InDelta(t, 1, counts.ByRequest["watch pods"], 0)
	})

	t.Run("keeps the client-go component of the user agent", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, map[string]float64{"manager": 6, "manager/leader-election": 1}, counts.ByUserAgent)
	})

	t.Run("counts deletes by object", func(t *testing.T) {
		t.Parallel()

		assert.Equal(t, map[string]float64{"pods/ws-a": 2}, counts.Deletes)
	})
}
