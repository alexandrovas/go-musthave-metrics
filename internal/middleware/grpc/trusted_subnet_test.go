package grpc

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestTrustedSubnetUnaryInterceptor(t *testing.T) {
	_, trustedSubnet, err := net.ParseCIDR("192.168.1.0/24")
	require.NoError(t, err)
	interceptor := TrustedSubnetUnaryInterceptor(trustedSubnet)

	tests := []struct {
		name    string
		ctx     context.Context
		wantErr bool
	}{
		{
			name:    "missing x-real-ip",
			ctx:     t.Context(),
			wantErr: true,
		},
		{
			name: "trusted address",
			ctx:  metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-real-ip", "192.168.1.23")),
		},
		{
			name:    "outside trusted subnet",
			ctx:     metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-real-ip", "10.0.0.1")),
			wantErr: true,
		},
		{
			name:    "invalid address",
			ctx:     metadata.NewIncomingContext(t.Context(), metadata.Pairs("x-real-ip", "not-an-ip")),
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			handlerCalled := false
			response, err := interceptor(tt.ctx, nil, &grpc.UnaryServerInfo{}, func(context.Context, any) (any, error) {
				handlerCalled = true
				return "handled", nil
			})

			if tt.wantErr {
				require.Equal(t, codes.PermissionDenied, status.Code(err))
				require.False(t, handlerCalled)
				return
			}

			require.NoError(t, err)
			require.True(t, handlerCalled)
			require.Equal(t, "handled", response)
		})
	}
}
