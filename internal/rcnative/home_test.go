package rcnative

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHomeDir(t *testing.T) {
	tests := []struct {
		name string
		home string
		want string
	}{
		{
			name: "uses HOME",
			home: "/home/user",
			want: "/home/user",
		},
		{
			name: "falls back when HOME is unset",
			home: "",
			want: Current().Home,
		},
		{
			// A container user without a passwd entry gets HOME=/.
			name: "falls back when HOME is the root directory",
			home: "/",
			want: Current().Home,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("HOME", tt.home)

			assert.Equal(t, tt.want, HomeDir())
		})
	}
}
