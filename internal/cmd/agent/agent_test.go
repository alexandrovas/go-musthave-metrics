package agent

import (
	"bytes"
	"compress/gzip"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/alexandrovas/go-musthave-metrics/internal/collectors"
	"github.com/alexandrovas/go-musthave-metrics/internal/config"
	"github.com/alexandrovas/go-musthave-metrics/internal/crypto"
	"github.com/alexandrovas/go-musthave-metrics/internal/models"
	"github.com/alexandrovas/go-musthave-metrics/internal/sign"
)

var testLogger = slog.New(slog.NewTextHandler(io.Discard, nil))

func ptr[T any](t T) *T {
	return &t
}

// fakeCollector — простой коллектор для тестов, реализующий collector.Collector.
// Хранит metrics в памяти и умеет восстанавливать counter-дельты при Restore,
// повторяя контракт реального baseCollector.
type fakeCollector struct {
	mu       sync.Mutex
	counters map[string]int64
	gauges   map[string]float64
}

type oneShotCollector struct {
	mu        sync.Mutex
	collected bool
}

func (c *oneShotCollector) Poll() {}

func (c *oneShotCollector) Collect() []collectors.PendingMetric {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.collected {
		return nil
	}
	c.collected = true
	delta := int64(1)
	return []collectors.PendingMetric{{
		Metric: models.Metrics{ID: "PollCount", MType: models.Counter, Delta: &delta},
		Restore: func() {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.collected = false
		},
	}}
}

func newFakeCollector(counters map[string]int64, gauges map[string]float64) *fakeCollector {
	return &fakeCollector{
		counters: counters,
		gauges:   gauges,
	}
}

func (f *fakeCollector) Poll() {}

func (f *fakeCollector) Collect() []collectors.PendingMetric {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []collectors.PendingMetric
	for name, v := range f.gauges {
		out = append(out, collectors.PendingMetric{
			Metric:  models.Metrics{ID: name, MType: models.Gauge, Value: &v},
			Restore: func() {},
		})
	}
	for name, d := range f.counters {
		out = append(out, collectors.PendingMetric{
			Metric: models.Metrics{ID: name, MType: models.Counter, Delta: &d},
			Restore: func() {
				f.restoreCounter(name, d)
			},
		})
		f.counters[name] = 0
	}
	return out
}

func (f *fakeCollector) restoreCounter(name string, delta int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.counters[name] += delta
}

func (f *fakeCollector) counter(name string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.counters[name]
}

func TestSendMetricsBatch(t *testing.T) {
	tests := []struct {
		metric  models.Metrics
		name    string
		status  int
		wantErr bool
	}{
		{models.Metrics{ID: "counter1", MType: models.Counter, Delta: ptr(int64(100))}, "ok", http.StatusOK, false},
		{models.Metrics{}, "bad request", http.StatusBadRequest, true},
		{models.Metrics{}, "not found", http.StatusNotFound, true},
		{models.Metrics{}, "server error", http.StatusInternalServerError, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()

			host := strings.TrimPrefix(srv.URL, "http://")
			a := &Agent{
				cfg: &config.AgentConfig{
					ServerAddress: host,
				},
				httpClient: srv.Client(),
				logger:     testLogger,
			}
			err := a.sendMetricsBatch(t.Context(), []models.Metrics{tc.metric})
			if tc.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

func newTestAgent(t *testing.T, host string, numWorkers uint16, collectors []collector, client *http.Client) *Agent {
	t.Helper()
	return &Agent{
		cfg: &config.AgentConfig{
			ServerAddress:  host,
			RateLimit:      numWorkers,
			PollInterval:   time.Second * 3,
			ReportInterval: time.Second * 1,
		},
		collectors: collectors,
		httpClient: client,
		jobs:       make(chan job, 64),
		logger:     testLogger,
	}
}

func startWorkers(t *testing.T, a *Agent, n uint16) *sync.WaitGroup {
	t.Helper()
	var wg sync.WaitGroup
	for idx := range n {
		wg.Go(func() { a.runWorker(t.Context(), idx) })
	}
	return &wg
}

func TestAgentReport(t *testing.T) {
	tests := []struct {
		name     string
		counters map[string]int64
		gauges   map[string]float64
	}{
		{
			name:     "gauge and counter",
			counters: map[string]int64{"PollCount": 3},
			gauges:   map[string]float64{"Alloc": 1024.0},
		},
		{
			name:     "float gauge",
			counters: map[string]int64{},
			gauges:   map[string]float64{"RandomValue": 0.5},
		},
		{
			name:     "counter only",
			counters: map[string]int64{"PollCount": 7},
			gauges:   map[string]float64{},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			received := make([]models.Metrics, 0)

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				assert.Equal(t, "/updates", r.URL.Path)
				assert.Equal(t, "application/json", r.Header.Get("Content-Type"))
				assert.Equal(t, "gzip", r.Header.Get("Content-Encoding"))

				zr, err := gzip.NewReader(r.Body)
				require.NoError(t, err)
				defer zr.Close()

				body, err := io.ReadAll(zr)
				require.NoError(t, err)

				var ms []models.Metrics
				err = json.Unmarshal(body, &ms)
				require.NoError(t, err)

				mu.Lock()
				received = append(received, ms...)
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()

			expectedCount := len(tc.gauges) + len(tc.counters)

			host := strings.TrimPrefix(srv.URL, "http://")
			a := newTestAgent(t, host, 2, []collector{
				newFakeCollector(tc.counters, tc.gauges),
			}, srv.Client())
			wg := startWorkers(t, a, 2)

			a.report(t.Context())
			close(a.jobs)
			wg.Wait()

			mu.Lock()
			defer mu.Unlock()

			require.Len(t, received, expectedCount)
		})
	}
}

func TestAgentReportBatch(t *testing.T) {
	const totalMetrics = 10

	var mu sync.Mutex
	received := make([]models.Metrics, 0)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		zr, err := gzip.NewReader(r.Body)
		require.NoError(t, err)
		defer zr.Close()

		body, err := io.ReadAll(zr)
		require.NoError(t, err)

		var ms []models.Metrics
		err = json.Unmarshal(body, &ms)
		require.NoError(t, err)

		mu.Lock()
		received = append(received, ms...)
		mu.Unlock()

		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	gauges := make(map[string]float64, totalMetrics)
	for i := range totalMetrics {
		gauges[fmt.Sprintf("gauge%d", i)] = float64(i)
	}

	host := strings.TrimPrefix(srv.URL, "http://")
	a := newTestAgent(t, host, 2, []collector{
		newFakeCollector(make(map[string]int64), gauges),
	}, srv.Client())
	wg := startWorkers(t, a, 2)

	a.report(t.Context())
	close(a.jobs)
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()

	assert.Len(t, received, totalMetrics, "all metrics must be sent in a single batch")
}

func TestAgentReportRestoresCounterOnFailedSend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	fc := newFakeCollector(map[string]int64{"PollCount": 5}, make(map[string]float64))

	host := strings.TrimPrefix(srv.URL, "http://")
	a := newTestAgent(t, host, 1, []collector{fc}, srv.Client())
	wg := startWorkers(t, a, 1)

	a.report(t.Context())
	close(a.jobs)
	wg.Wait()

	// отправка не удалась (500) — дельта должна вернуться в счётчик, а не потеряться
	assert.Equal(t, int64(5), fc.counter("PollCount"))
}

func TestAgentRunDrainsActiveSendOnSIGTERM(t *testing.T) {
	requestStarted := make(chan struct{})
	requestFinished := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(requestStarted)
		time.Sleep(100 * time.Millisecond)
		close(requestFinished)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	a := &Agent{
		cfg: &config.AgentConfig{
			ServerAddress:  host,
			RateLimit:      1,
			PollInterval:   time.Hour,
			ReportInterval: 10 * time.Millisecond,
		},
		collectors:     []collector{&oneShotCollector{}},
		httpClient:     srv.Client(),
		jobs:           make(chan job, 1),
		logger:         testLogger,
		retryIntervals: nil,
	}

	runDone := make(chan error, 1)
	go func() { runDone <- a.Run() }()
	select {
	case <-requestStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not start sending metrics")
	}

	process, err := os.FindProcess(os.Getpid())
	require.NoError(t, err)
	require.NoError(t, process.Signal(syscall.SIGTERM))

	select {
	case err := <-runDone:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not stop after SIGTERM")
	}
	select {
	case <-requestFinished:
	default:
		t.Fatal("agent stopped before the active request completed")
	}
}

// --- retry tests ---

func TestIsRetriableSendError(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil error", nil, false},
		{"connection refused (net.OpError)", &net.OpError{Op: "dial", Err: errors.New("connection refused")}, true},
		{"business error (non-200 status)", fmt.Errorf("unexpected status %s", "500 Internal Server Error"), false},
		{"json encode error", fmt.Errorf("json encode error: %w", errors.New("boom")), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, isRetriableSendError(tc.err))
		})
	}
}

// TestAgentReportDoesNotRetryOnBusinessError убеждается, что при неуспешном
// HTTP-статусе (не проблема соединения) агент не выполняет дополнительных
// попыток — retryIntervals заведомо большие, но тест должен завершиться быстро.
func TestAgentReportDoesNotRetryOnBusinessError(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	a := &Agent{
		cfg:            &config.AgentConfig{ServerAddress: host},
		httpClient:     srv.Client(),
		logger:         testLogger,
		retryIntervals: []time.Duration{time.Minute, time.Minute, time.Minute},
	}

	err := a.sendMetricsBatch(t.Context(), []models.Metrics{
		{ID: "PollCount", MType: models.Counter, Delta: ptr(int64(5))},
	})
	assert.Error(t, err)
	assert.Equal(t, int32(1), attempts.Load(), "non-connection errors must not be retried")
}

// TestSendDataRetriesOnConnectionRefused проверяет полный retry-путь: агент не
// может установить соединение (никто не слушает адрес), несколько попыток
// проваливаются, а как только сервер поднимается — очередная попытка успешна.
func TestSendDataRetriesOnConnectionRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close()) // освобождаем порт — пока никто не слушает

	var received atomic.Int32
	go func() {
		time.Sleep(15 * time.Millisecond) // даём агенту сделать пару неудачных попыток
		ln2, err := net.Listen("tcp", addr)
		if err != nil {
			return
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/updates", func(w http.ResponseWriter, r *http.Request) {
			received.Add(1)
			w.WriteHeader(http.StatusOK)
		})
		httpSrv := &http.Server{Handler: mux}
		t.Cleanup(func() { httpSrv.Close() })
		_ = httpSrv.Serve(ln2)
	}()

	a := &Agent{
		cfg:            &config.AgentConfig{ServerAddress: addr},
		httpClient:     http.DefaultClient,
		logger:         testLogger,
		retryIntervals: []time.Duration{5 * time.Millisecond, 5 * time.Millisecond, 50 * time.Millisecond},
	}

	err = a.sendMetricsBatch(t.Context(), []models.Metrics{
		{ID: "x", MType: models.Counter, Delta: ptr(int64(1))},
	})
	require.NoError(t, err, "should eventually succeed once the server starts listening")
	assert.Equal(t, int32(1), received.Load())
}

// --- signing tests ---

func TestSendMetricsBatchSetsHashHeaderWhenKeyConfigured(t *testing.T) {
	var gotHash string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHash = r.Header.Get(hashHeader)
		zr, err := gzip.NewReader(r.Body)
		require.NoError(t, err)
		defer zr.Close()
		gotBody, err = io.ReadAll(zr)
		require.NoError(t, err)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	a := &Agent{
		cfg:        &config.AgentConfig{ServerAddress: host, Key: "secret"},
		httpClient: srv.Client(),
		logger:     testLogger,
	}

	metrics := []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: ptr(int64(5))}}
	require.NoError(t, a.sendMetricsBatch(t.Context(), metrics))

	require.NotEmpty(t, gotHash)
	assert.Equal(t, sign.Compute(gotBody, "secret"), gotHash)
}

func TestSendMetricsBatchOmitsHashHeaderWhenNoKey(t *testing.T) {
	var gotHash string
	sawHeader := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotHash, sawHeader = r.Header.Get(hashHeader), r.Header.Get(hashHeader) != ""
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	a := &Agent{
		cfg:        &config.AgentConfig{ServerAddress: host},
		httpClient: srv.Client(),
		logger:     testLogger,
	}

	metrics := []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: ptr(int64(5))}}
	require.NoError(t, a.sendMetricsBatch(t.Context(), metrics))

	assert.False(t, sawHeader, "no key configured — request must not carry a hash header")
	assert.Empty(t, gotHash)
}

func TestSendMetricsBatchSetsRealIPHeaderWhenConfigured(t *testing.T) {
	var gotIP string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotIP = r.Header.Get(realIPHeader)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	a := &Agent{
		cfg:        &config.AgentConfig{ServerAddress: host},
		httpClient: srv.Client(),
		logger:     testLogger,
		realIP:     "10.0.0.5",
	}

	metrics := []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: ptr(int64(5))}}
	require.NoError(t, a.sendMetricsBatch(t.Context(), metrics))

	assert.Equal(t, "10.0.0.5", gotIP)
}

func TestSendMetricsBatchOmitsRealIPHeaderWhenNotConfigured(t *testing.T) {
	sawHeader := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawHeader = r.Header.Get(realIPHeader) != ""
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	a := &Agent{
		cfg:        &config.AgentConfig{ServerAddress: host},
		httpClient: srv.Client(),
		logger:     testLogger,
	}

	metrics := []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: ptr(int64(5))}}
	require.NoError(t, a.sendMetricsBatch(t.Context(), metrics))

	assert.False(t, sawHeader, "no real IP configured — request must not carry an X-Real-IP header")
}

func TestSendMetricsBatchEncryptsWhenCryptoKeyConfigured(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	publicDER, err := x509.MarshalPKIXPublicKey(&privateKey.PublicKey)
	require.NoError(t, err)
	publicKeyPath := filepath.Join(t.TempDir(), "public.pem")
	require.NoError(t, os.WriteFile(publicKeyPath, pem.EncodeToMemory(&pem.Block{
		Type: "PUBLIC KEY", Bytes: publicDER,
	}), 0o600))

	type handlerResult struct {
		metrics []models.Metrics
		err     error
	}
	results := make(chan handlerResult, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		result := handlerResult{}
		body, err := io.ReadAll(r.Body)
		if err == nil {
			body, err = crypto.Decrypt(privateKey, body)
		}
		if err == nil {
			var zr *gzip.Reader
			zr, err = gzip.NewReader(bytes.NewReader(body))
			if err == nil {
				body, err = io.ReadAll(zr)
				if closeErr := zr.Close(); err == nil {
					err = closeErr
				}
			}
		}
		if err == nil {
			err = json.Unmarshal(body, &result.metrics)
		}
		result.err = err
		results <- result
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	a := &Agent{
		cfg:        &config.AgentConfig{ServerAddress: host, CryptoKey: publicKeyPath},
		httpClient: srv.Client(),
		logger:     testLogger,
	}
	// В тесте отправка вызывается напрямую, без Run(), который загружает ключ при старте.
	require.NoError(t, a.loadCryptoKey())
	want := []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: ptr(int64(5))}}
	sendErr := a.sendMetricsBatch(t.Context(), want)
	result := <-results
	require.NoError(t, result.err)
	require.NoError(t, sendErr)
	require.Equal(t, want, result.metrics)
}
