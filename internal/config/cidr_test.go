package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseCIDR(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantNil bool
		wantErr bool
	}{
		{
			name:  "valid ipv4 subnet",
			input: "192.168.1.0/24",
			want:  "192.168.1.0/24",
		},
		{
			name:    "empty string returns nil",
			input:   "",
			wantNil: true,
		},
		{
			name:  "valid ipv6 subnet",
			input: "2001:db8::/32",
			want:  "2001:db8::/32",
		},
		{
			name:  "host bits are masked",
			input: "192.168.1.42/24",
			want:  "192.168.1.0/24",
		},
		{
			name:    "invalid cidr",
			input:   "not-a-cidr",
			wantErr: true,
		},
		{
			name:    "invalid ip address",
			input:   "999.1.1.1/24",
			wantErr: true,
		},
		{
			name:    "ip without mask",
			input:   "192.168.1.0",
			wantErr: true,
		},
		{
			name:    "mask out of range",
			input:   "192.168.1.0/33",
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseCIDR(tt.input)
			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, got)
				return
			}

			require.NoError(t, err)
			if tt.wantNil {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, tt.want, got.String())
		})
	}
}
