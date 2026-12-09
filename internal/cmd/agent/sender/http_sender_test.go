package sender

import (
	"errors"
	"fmt"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestIsRetriableSendError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil error", err: nil, want: false},
		{
			name: "connection refused",
			err:  &net.OpError{Op: "dial", Err: errors.New("connection refused")},
			want: true,
		},
		{
			name: "business error",
			err:  fmt.Errorf("unexpected status %s", "500 Internal Server Error"),
			want: false,
		},
		{
			name: "JSON encoding error",
			err:  fmt.Errorf("json encode error: %w", errors.New("boom")),
			want: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isRetriableSendError(tc.err))
		})
	}
}
