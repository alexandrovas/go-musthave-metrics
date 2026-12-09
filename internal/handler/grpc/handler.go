package grpc

import (
	"context"

	"github.com/alexandrovas/go-musthave-metrics/internal/models"
	pb "github.com/alexandrovas/go-musthave-metrics/internal/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// MetricsService — часть бизнес-логики, необходимая gRPC-обработчику.
type MetricsService interface {
	UpdateMetrics(ctx context.Context, metrics []models.Metrics) error
}

// Handler реализует сгенерированный gRPC-сервис Metrics.
type Handler struct {
	pb.UnimplementedMetricsServer
	service MetricsService
}

// NewHandler создаёт gRPC-обработчик метрик.
func NewHandler(service MetricsService) *Handler {
	return &Handler{service: service}
}

// UpdateMetrics проверяет пакет метрик и сохраняет его через настроенный сервис.
func (h *Handler) UpdateMetrics(ctx context.Context, request *pb.UpdateMetricsRequest) (*pb.UpdateMetricsResponse, error) {
	metrics := make([]models.Metrics, 0, len(request.GetMetrics()))
	for i, metric := range request.GetMetrics() {
		if metric == nil || metric.GetId() == "" {
			return nil, status.Errorf(codes.InvalidArgument, "metric %d has no id", i)
		}

		switch metric.GetType() {
		case pb.Metric_GAUGE:
			value := metric.GetValue()
			metrics = append(metrics, models.Metrics{
				ID: metric.GetId(), MType: models.Gauge, Value: &value,
			})
		case pb.Metric_COUNTER:
			delta := metric.GetDelta()
			metrics = append(metrics, models.Metrics{
				ID: metric.GetId(), MType: models.Counter, Delta: &delta,
			})
		default:
			return nil, status.Errorf(codes.InvalidArgument, "metric %d has unknown type %d", i, metric.GetType())
		}
	}

	if err := h.service.UpdateMetrics(ctx, metrics); err != nil {
		return nil, status.Errorf(codes.Internal, "update metrics: %v", err)
	}
	return &pb.UpdateMetricsResponse{}, nil
}
