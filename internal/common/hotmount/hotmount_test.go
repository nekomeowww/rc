package hotmount

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validMount(name, mountPath string) Mount {
	return Mount{
		Name:      name,
		Worktree:  "wt-" + name,
		ClaimName: "pvc-" + name,
		Path:      mountPath,
		Carrier:   "ws-hot-carrier",
		Volume:    "v-" + name,
	}
}

func TestEncode(t *testing.T) {
	t.Parallel()

	t.Run("sorts mounts and round-trips through Decode", func(t *testing.T) {
		t.Parallel()

		value, err := Encode(Desired{Mounts: []Mount{validMount("b", "b"), validMount("a", "a")}})
		require.NoError(t, err)

		decoded, err := Decode(value)
		require.NoError(t, err)
		require.Len(t, decoded.Mounts, 2)
		assert.Equal(t, "a", decoded.Mounts[0].Name)
		assert.Equal(t, "b", decoded.Mounts[1].Name)
	})

	t.Run("rejects overlapping paths", func(t *testing.T) {
		t.Parallel()

		_, err := Encode(Desired{Mounts: []Mount{validMount("a", "src"), validMount("b", "src/inner")}})
		require.Error(t, err)
	})

	t.Run("rejects escaping and absolute paths", func(t *testing.T) {
		t.Parallel()

		for _, bad := range []string{"../x", "/abs", "a/../b", ".", ""} {
			_, err := Encode(Desired{Mounts: []Mount{validMount("a", bad)}})
			assert.Errorf(t, err, "path %q", bad)
		}
	})

	t.Run("rejects duplicate names", func(t *testing.T) {
		t.Parallel()

		_, err := Encode(Desired{Mounts: []Mount{validMount("a", "x"), validMount("a", "y")}})
		require.Error(t, err)
	})
}

func TestDecode(t *testing.T) {
	t.Parallel()

	t.Run("treats an empty value as no mounts", func(t *testing.T) {
		t.Parallel()

		decoded, err := Decode("")
		require.NoError(t, err)
		assert.Empty(t, decoded.Mounts)
	})

	t.Run("rejects malformed JSON", func(t *testing.T) {
		t.Parallel()

		_, err := Decode("{")
		require.Error(t, err)
	})
}

func TestMountSignature(t *testing.T) {
	t.Parallel()

	t.Run("ignores the carrier, volume, and detach request", func(t *testing.T) {
		t.Parallel()

		base := validMount("a", "a")
		moved := base
		moved.Carrier, moved.Volume, moved.Detach = "other", "other", true
		assert.Equal(t, base.Signature(), moved.Signature())
		assert.Equal(t, base.ConditionType(), moved.ConditionType())
	})

	t.Run("changes with the claim", func(t *testing.T) {
		t.Parallel()

		base := validMount("a", "a")
		other := base
		other.ClaimName = "pvc-other"
		assert.NotEqual(t, base.Signature(), other.Signature())
	})

	t.Run("builds a condition type rc-node can recognize", func(t *testing.T) {
		t.Parallel()

		conditionType := validMount("a", "a").ConditionType()
		assert.True(t, IsConditionType(conditionType))
		assert.False(t, IsConditionType("Ready"))
		assert.LessOrEqual(t, len(conditionType)-len(DriverName)-1, 63)
	})
}

func TestIsRole(t *testing.T) {
	t.Parallel()

	assert.True(t, IsRole(RoleWorkspace))
	assert.True(t, IsRole(RoleRoots))
	assert.False(t, IsRole("other"))
	assert.False(t, IsRole(""))
}

func TestParseOwner(t *testing.T) {
	t.Parallel()

	t.Run("reads the uid and gid", func(t *testing.T) {
		t.Parallel()

		uid, gid, err := ParseOwner(map[string]string{AttributeUID: "1000", AttributeGID: "2000"})
		require.NoError(t, err)
		assert.Equal(t, 1000, uid)
		assert.Equal(t, 2000, gid)
	})

	t.Run("rejects a missing, negative, or too large id", func(t *testing.T) {
		t.Parallel()

		for _, attributes := range []map[string]string{
			{AttributeGID: "2000"},
			{AttributeUID: "-1", AttributeGID: "2000"},
			{AttributeUID: "1000", AttributeGID: "4294967296"},
		} {
			_, _, err := ParseOwner(attributes)
			assert.Error(t, err, attributes)
		}
	})
}
