package sender

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"

	"github.com/alexandrovas/go-musthave-metrics/internal/config"
	"github.com/alexandrovas/go-musthave-metrics/internal/models"
	pb "github.com/alexandrovas/go-musthave-metrics/internal/proto"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"
)

var senderTestLogger = slog.New(slog.NewTextHandler(io.Discard, nil))

type recordingMetricsServer struct {
	pb.UnimplementedMetricsServer
	requests  chan *pb.UpdateMetricsRequest
	clientIPs chan string
}

func (s *recordingMetricsServer) UpdateMetrics(ctx context.Context, request *pb.UpdateMetricsRequest) (*pb.UpdateMetricsResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	ips := md.Get("x-real-ip")
	clientIP := ""
	if len(ips) > 0 {
		clientIP = ips[0]
	}
	s.requests <- request
	s.clientIPs <- clientIP
	return &pb.UpdateMetricsResponse{}, nil
}

func TestGRPCSenderSendsMetricsAndAgentIP(t *testing.T) {
	listener := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer()
	service := &recordingMetricsServer{
		requests:  make(chan *pb.UpdateMetricsRequest, 1),
		clientIPs: make(chan string, 1),
	}
	pb.RegisterMetricsServer(grpcServer, service)
	go func() { _ = grpcServer.Serve(listener) }()
	t.Cleanup(func() {
		grpcServer.Stop()
		_ = listener.Close()
	})

	conn, err := grpc.NewClient("passthrough:///bufconn",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	delta := int64(8)
	value := 42.25
	sender := &grpcSender{
		client:  pb.NewMetricsClient(conn),
		timeout: 5 * time.Second,
		realIP:  "192.168.1.42",
	}
	err = sender.SendBatch(t.Context(), []models.Metrics{
		{ID: "PollCount", MType: models.Counter, Delta: &delta},
		{ID: "HeapAlloc", MType: models.Gauge, Value: &value},
	})
	require.NoError(t, err)

	request := <-service.requests
	require.Len(t, request.GetMetrics(), 2)
	require.Equal(t, "PollCount", request.GetMetrics()[0].GetId())
	require.Equal(t, pb.Metric_COUNTER, request.GetMetrics()[0].GetType())
	require.Equal(t, delta, request.GetMetrics()[0].GetDelta())
	require.Equal(t, "HeapAlloc", request.GetMetrics()[1].GetId())
	require.Equal(t, pb.Metric_GAUGE, request.GetMetrics()[1].GetType())
	require.Equal(t, value, request.GetMetrics()[1].GetValue())
	require.Equal(t, "192.168.1.42", <-service.clientIPs)
}

func TestNewGRPCSenderResolvesAddressAndIPWithoutHTTPKey(t *testing.T) {
	const address = "127.0.0.1:12345"
	newSender, err := New(&config.AgentConfig{
		GRPCAddress: address,
		CryptoKey:   "missing-http-public-key.pem",
	}, senderTestLogger)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, newSender.Close()) })

	grpcSender, ok := newSender.(*grpcSender)
	require.True(t, ok)
	require.Equal(t, address, grpcSender.ServerAddress())
	require.NotEmpty(t, grpcSender.realIP)
}
