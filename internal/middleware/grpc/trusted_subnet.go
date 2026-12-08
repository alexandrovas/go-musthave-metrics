package grpc

import (
	"context"
	"fmt"
	"net"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// TrustedSubnetUnaryInterceptor отклоняет RPC-запросы, если metadata x-real-ip
// отсутствует, содержит некорректный IP или адрес не входит в доверенную подсеть.
// Проверка параметра subnet на nil должна быть на вызывающей стороне.
func TrustedSubnetUnaryInterceptor(subnet *net.IPNet) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		md, ok := metadata.FromIncomingContext(ctx)
		if !ok {
			return nil, status.Error(codes.PermissionDenied, "missing x-real-ip metadata")
		}
		ips := md.Get("x-real-ip")
		if len(ips) == 0 {
			return nil, status.Error(codes.PermissionDenied, "missing x-real-ip metadata")
		}
		ip := net.ParseIP(ips[0])
		if ip == nil || !subnet.Contains(ip) {
			return nil, status.Error(codes.PermissionDenied, fmt.Sprintf("agent IP %q is outside trusted subnet", ips[0]))
		}
		return handler(ctx, request)
	}
}
