package agent

import (
	"context"
	"errors"
	"log/slog"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/alexandrovas/go-musthave-metrics/internal/cmd/agent/sender"
	"github.com/alexandrovas/go-musthave-metrics/internal/collectors"
	"github.com/alexandrovas/go-musthave-metrics/internal/config"
	"github.com/alexandrovas/go-musthave-metrics/internal/models"
)

// job — единица работы воркера: пакет метрик, поставленный в очередь на отправку.
type job struct {
	metrics []collectors.PendingMetric
}

// collector — общий интерфейс коллектора
type collector interface {
	// Обновляет внутреннее хранилище
	Poll()

	// Cнимает с хранилища снимок накопленных метрик
	Collect() []collectors.PendingMetric
}

// Компиляционная проверка: коллекторы удовлетворяют интерфейсу collector.
var (
	_ collector = (*collectors.Runtime)(nil)
	_ collector = (*collectors.Gopsutil)(nil)
)

// Agent — агент сбора метрик: опрашивает коллекторы и отправляет снимки на сервер.
type Agent struct {
	cfg        *config.AgentConfig
	collectors []collector
	sender     sender.Sender
	jobs       chan job
	logger     *slog.Logger
}

// New создаёт агента с коллекторами runtime- и системных метрик.
func New(cfg *config.AgentConfig, logger *slog.Logger) *Agent {
	return &Agent{
		cfg: cfg,
		collectors: []collector{
			collectors.NewRuntime(logger.With("collector", "runtime")),
			collectors.NewGopsutil(logger.With("collector", "gopsutil")),
		},
		jobs:   make(chan job, cfg.RateLimit),
		logger: logger,
	}
}

// Run запускает сбор и отправку метрик до SIGTERM, SIGINT или SIGQUIT. При
// завершении останавливает опрос, отправляет финальный снимок и дожидается
// отправки всех заданий из очереди.
func (a *Agent) Run() error {
	sender, err := sender.New(a.cfg, a.logger)
	if err != nil {
		return err
	}
	a.sender = sender

	defer func() {
		if err := a.sender.Close(); err != nil {
			a.logger.Warn("close metrics sender", "error", err)
		}
	}()

	a.logger.Info("Agent is running", "server", a.sender.ServerAddress(), "rate_limit", a.cfg.RateLimit)

	ctx, cancel := signal.NotifyContext(context.Background(),
		syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	defer cancel()

	var workersWG sync.WaitGroup
	var runWG sync.WaitGroup

	// run multiple workers to push metrics; их количество ограничивает число
	// одновременно исходящих запросов на сервер сверху (rate limit).
	a.logger.Info("Start push workers", "count", a.cfg.RateLimit)
	for idx := range a.cfg.RateLimit {
		workersWG.Go(func() {
			a.runWorker(context.Background(), idx)
		})
	}

	// run report metrics goroutine
	runWG.Go(func() {
		a.runReporting(ctx)
	})

	// run poll metrics goroutine — внутри запускает по горутине на каждый
	// коллектор.
	runWG.Go(func() {
		a.runPolling(ctx)
	})

	<-ctx.Done()
	runWG.Wait()

	// Забираем последний снимок после остановки опроса и отчётности.
	a.report(context.Background())
	close(a.jobs)
	workersWG.Wait()

	a.logger.Info("Agent stopped")
	return nil
}

func (a *Agent) runReporting(ctx context.Context) {
	timer := time.NewTicker(a.cfg.ReportInterval)
	a.logger.Debug("Reporting process started...", "interval", a.cfg.ReportInterval)
	for {
		select {
		case <-timer.C:
			a.report(ctx)
		case <-ctx.Done():
			timer.Stop()
			a.logger.Debug("Reporting stopped")
			return
		}
	}
}

// runPolling запускает независимую горутину опроса для каждого коллектора.
func (a *Agent) runPolling(ctx context.Context) {
	var wg sync.WaitGroup
	for _, c := range a.collectors {
		wg.Go(func() {
			col := c

			timer := time.NewTicker(a.cfg.PollInterval)
			defer timer.Stop()

			for {
				select {
				case <-timer.C:
					col.Poll()
				case <-ctx.Done():
					return
				}
			}
		})
	}
	wg.Wait()
	a.logger.Debug("Polling stopped")
}

func (a *Agent) runWorker(ctx context.Context, idx uint16) {
	log := a.logger.With("worker", idx)
	for {
		select {
		case j, ok := <-a.jobs:
			if !ok || len(j.metrics) == 0 {
				return
			}

			metrics := make([]models.Metrics, len(j.metrics))
			for i, m := range j.metrics {
				metrics[i] = m.Metric
			}
			if err := a.sendMetricsBatch(ctx, metrics); err != nil {
				log.Error("send metrics batch", "error", err)
				for _, pm := range j.metrics {
					pm.Restore()
				}
			}

		case <-ctx.Done():
			return
		}
	}
}

func (a *Agent) report(ctx context.Context) {
	// снимаем снимки со всех коллекторов параллельно и объединяем результаты
	results := make([][]collectors.PendingMetric, len(a.collectors))
	var wg sync.WaitGroup
	for i, c := range a.collectors {
		wg.Go(func() {
			results[i] = c.Collect()
		})
	}
	wg.Wait()

	// объединяем метрики в один slice
	var pendingMetrics []collectors.PendingMetric
	for _, r := range results {
		pendingMetrics = append(pendingMetrics, r...)
	}

	// если метрик нет, выходим
	if len(pendingMetrics) == 0 {
		return
	}

	select {
	case a.jobs <- job{
		metrics: pendingMetrics,
	}:
	case <-ctx.Done():
		// restore all metrics state
		for _, p := range pendingMetrics {
			p.Restore()
		}
	}

	a.logger.Debug("Metrics successfully scheduled to send")
}

func (a *Agent) sendMetricsBatch(ctx context.Context, metrics []models.Metrics) error {
	if a.sender == nil {
		return errors.New("metrics sender is not initialized")
	}
	return a.sender.SendBatch(ctx, metrics)
}
