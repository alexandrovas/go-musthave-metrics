package grpc

import (
	"io"
	"log/slog"
	"testing"

	"github.com/alexandrovas/go-musthave-metrics/internal/proto"
	"github.com/alexandrovas/go-musthave-metrics/internal/repository"
	"github.com/alexandrovas/go-musthave-metrics/internal/service"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestUpdateMetricsHandler(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	store := repository.NewMemStorage(logger, "")
	handler := NewHandler(service.NewMetricsService(store))

	request := (proto.UpdateMetricsRequest_builder{Metrics: []*proto.Metric{
		(proto.Metric_builder{Id: "HeapAlloc", Type: proto.Metric_GAUGE, Value: 12.5}).Build(),
		(proto.Metric_builder{Id: "PollCount", Type: proto.Metric_COUNTER, Delta: 4}).Build(),
	}}).Build()
	_, err := handler.UpdateMetrics(t.Context(), request)
	require.NoError(t, err)

	gauge, ok, err := store.GetGauge(t.Context(), "HeapAlloc")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 12.5, gauge)
	counter, ok, err := store.GetCounter(t.Context(), "PollCount")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, int64(4), counter)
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
