package sender

import (
	"context"
	"fmt"
	"time"

	"github.com/alexandrovas/go-musthave-metrics/internal/config"
	"github.com/alexandrovas/go-musthave-metrics/internal/models"
	pb "github.com/alexandrovas/go-musthave-metrics/internal/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
)

type grpcSender struct {
	client        pb.MetricsClient
	conn          *grpc.ClientConn
	serverAddress string
	timeout       time.Duration
	realIP        string
}

func newGRPCSender(cfg *config.AgentConfig) (*grpcSender, error) {
	realIP, err := outboundIP(cfg.GRPCAddress)
	if err != nil {
		return nil, fmt.Errorf("determine local IP: %w", err)
	}

	conn, err := grpc.NewClient(cfg.GRPCAddress,
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("create gRPC client: %w", err)
	}

	return &grpcSender{
		client:        pb.NewMetricsClient(conn),
		conn:          conn,
		serverAddress: cfg.GRPCAddress,
		timeout:       cfg.GRPCTimeout,
		realIP:        realIP,
	}, nil
}

func (s *grpcSender) ServerAddress() string { return s.serverAddress }

func (s *grpcSender) SendBatch(ctx context.Context, metrics []models.Metrics) error {
	grpcMetrics := make([]*pb.Metric, 0, len(metrics))
	for i, metric := range metrics {
		grpcMetric := pb.Metric_builder{Id: metric.ID}
		switch metric.MType {
		case models.Gauge:
			if metric.Value == nil {
				return fmt.Errorf("metric %d (%q) has no gauge value", i, metric.ID)
			}
			grpcMetric.Type = pb.Metric_GAUGE
			grpcMetric.Value = *metric.Value
		case models.Counter:
			if metric.Delta == nil {
				return fmt.Errorf("metric %d (%q) has no counter delta", i, metric.ID)
			}
			grpcMetric.Type = pb.Metric_COUNTER
			grpcMetric.Delta = *metric.Delta
		default:
			return fmt.Errorf("metric %d (%q) has unknown type %q", i, metric.ID, metric.MType)
		}
		grpcMetrics = append(grpcMetrics, grpcMetric.Build())
	}
	request := (pb.UpdateMetricsRequest_builder{Metrics: grpcMetrics}).Build()

	if s.realIP != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "x-real-ip", s.realIP)
	}
	callCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()
	if _, err := s.client.UpdateMetrics(callCtx, request); err != nil {
		return fmt.Errorf("gRPC UpdateMetrics: %w", err)
	}
	return nil
}

func (s *grpcSender) Close() error {
	if s.conn == nil {
		return nil
	}
	return s.conn.Close()
}
