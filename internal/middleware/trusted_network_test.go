package middleware

import (
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequireTrustedSubnet(t *testing.T) {
	_, ipv4Subnet, err := net.ParseCIDR("192.168.1.0/24")
	require.NoError(t, err)
	_, ipv6Subnet, err := net.ParseCIDR("2001:db8::/32")
	require.NoError(t, err)

	tests := []struct {
		name       string
		subnet     *net.IPNet
		realIP     string
		wantStatus int
	}{
		{
			name:       "ipv4 inside subnet is accepted",
			subnet:     ipv4Subnet,
			realIP:     "192.168.1.42",
			wantStatus: http.StatusOK,
		},
		{
			name:       "ipv4 outside subnet is rejected",
			subnet:     ipv4Subnet,
			realIP:     "10.0.0.1",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "missing header is rejected",
			subnet:     ipv4Subnet,
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "invalid ip is rejected",
			subnet:     ipv4Subnet,
			realIP:     "not-an-ip",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "ipv6 inside subnet is accepted",
			subnet:     ipv6Subnet,
			realIP:     "2001:db8::1",
			wantStatus: http.StatusOK,
		},
		{
			name:       "ipv6 outside subnet is rejected",
			subnet:     ipv6Subnet,
			realIP:     "2001:db9::1",
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "ipv4 against ipv6 subnet is rejected",
			subnet:     ipv6Subnet,
			realIP:     "192.168.1.1",
			wantStatus: http.StatusForbidden,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var called bool
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodPost, "/", nil)
			if tt.realIP != "" {
				req.Header.Set(xRealIPHeader, tt.realIP)
			}

			rec := httptest.NewRecorder()
			RequireTrustedSubnet(tt.subnet)(next).ServeHTTP(rec, req)

			assert.Equal(t, tt.wantStatus, rec.Code)
			assert.Equal(t, tt.wantStatus == http.StatusOK, called)
		})
	}
}
