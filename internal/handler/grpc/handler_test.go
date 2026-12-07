package grpc

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"

	"github.com/alexandrovas/go-musthave-metrics/internal/proto"
	"github.com/alexandrovas/go-musthave-metrics/internal/repository"
	"github.com/alexandrovas/go-musthave-metrics/internal/service"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func TestUpdateMetricsAndTrustedSubnetInterceptor(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := repository.NewMemStorage(logger, "")
	_, trustedSubnet, err := net.ParseCIDR("192.168.1.0/24")
	require.NoError(t, err)

	listener := bufconn.Listen(1024 * 1024)
	server := grpc.NewServer(grpc.UnaryInterceptor(TrustedSubnetUnaryInterceptor(trustedSubnet)))
	proto.RegisterMetricsServer(server, NewHandler(service.NewMetricsService(store)))
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})

	conn, err := grpc.NewClient("passthrough:///bufconn",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	client := proto.NewMetricsClient(conn)

	request := (proto.UpdateMetricsRequest_builder{Metrics: []*proto.Metric{
		(proto.Metric_builder{Id: "HeapAlloc", Type: proto.Metric_GAUGE, Value: 12.5}).Build(),
		(proto.Metric_builder{Id: "PollCount", Type: proto.Metric_COUNTER, Delta: 4}).Build(),
	}}).Build()
	ctx := metadata.NewOutgoingContext(t.Context(), metadata.Pairs("x-real-ip", "192.168.1.23"))
	_, err = client.UpdateMetrics(ctx, request)
	require.NoError(t, err)

	gauge, ok, err := store.GetGauge(t.Context(), "HeapAlloc")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 12.5, gauge)
	counter, ok, err := store.GetCounter(t.Context(), "PollCount")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, int64(4), counter)

	_, err = client.UpdateMetrics(t.Context(), request)
	require.Equal(t, codes.PermissionDenied, status.Code(err))

	outsideCtx := metadata.NewOutgoingContext(t.Context(), metadata.Pairs("x-real-ip", "10.0.0.1"))
	_, err = client.UpdateMetrics(outsideCtx, request)
	require.Equal(t, codes.PermissionDenied, status.Code(err))
}

func TestUpdateMetricsRejectsInvalidMetric(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := repository.NewMemStorage(logger, "")
	handler := NewHandler(service.NewMetricsService(store))

	request := (proto.UpdateMetricsRequest_builder{Metrics: []*proto.Metric{
		(proto.Metric_builder{Id: "", Type: proto.Metric_GAUGE}).Build(),
	}}).Build()
	_, err := handler.UpdateMetrics(t.Context(), request)
	require.Equal(t, codes.InvalidArgument, status.Code(err))
}
