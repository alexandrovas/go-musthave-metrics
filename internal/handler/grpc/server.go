package grpc

import (
	"net"

	middlewareGrpc "github.com/alexandrovas/go-musthave-metrics/internal/middleware/grpc"
	pb "github.com/alexandrovas/go-musthave-metrics/internal/proto"
	"github.com/alexandrovas/go-musthave-metrics/internal/service"
	"google.golang.org/grpc"
)

type serverOptions struct {
	trustedSubnet *net.IPNet
}

// Option задаёт дополнительную настройку gRPC-сервера.
type Option func(*serverOptions)

// WithTrustedSubnet включает проверку IP агента по доверенной подсети.
func WithTrustedSubnet(subnet *net.IPNet) Option {
	return func(options *serverOptions) {
		options.trustedSubnet = subnet
	}
}

// NewServer собирает gRPC-сервер, регистрирует сервис метрик и настраивает
// interceptor-ы согласно переданным параметрам.
func NewServer(repo service.Repository, opts ...Option) *grpc.Server {
	options := serverOptions{}
	for _, option := range opts {
		if option != nil {
			option(&options)
		}
	}

	var grpcOpts []grpc.ServerOption
	if options.trustedSubnet != nil {
		grpcOpts = append(grpcOpts,
			grpc.UnaryInterceptor(middlewareGrpc.TrustedSubnetUnaryInterceptor(options.trustedSubnet)))
	}

	server := grpc.NewServer(grpcOpts...)
	pb.RegisterMetricsServer(server, NewHandler(service.NewMetricsService(repo)))
	return server
}
