package sender

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/alexandrovas/go-musthave-metrics/internal/config"
	"github.com/alexandrovas/go-musthave-metrics/internal/crypto"
	"github.com/alexandrovas/go-musthave-metrics/internal/models"
	"github.com/alexandrovas/go-musthave-metrics/internal/pool"
	"github.com/alexandrovas/go-musthave-metrics/internal/retry"
	"github.com/alexandrovas/go-musthave-metrics/internal/sign"
)

const (
	hashHeader   = "HashSHA256"
	realIPHeader = "X-Real-IP"
)

type httpSender struct {
	serverAddress  string
	cfg            *config.AgentConfig
	client         *http.Client
	logger         *slog.Logger
	retryIntervals []time.Duration
	cryptoKey      *rsa.PublicKey
	realIP         string
	buffersPool    *pool.Pool[*bytes.Buffer]
	buffersOnce    sync.Once
}

func newHTTPSender(cfg *config.AgentConfig, logger *slog.Logger) (*httpSender, error) {
	realIP, err := outboundIP(cfg.ServerAddress)
	if err != nil {
		return nil, fmt.Errorf("determine local IP: %w", err)
	}

	sender := &httpSender{
		serverAddress:  cfg.ServerAddress,
		cfg:            cfg,
		client:         &http.Client{Timeout: cfg.HTTPTimeout},
		logger:         logger,
		retryIntervals: retry.Intervals,
		realIP:         realIP,
	}
	if cfg.CryptoKey != "" {
		key, err := crypto.LoadPublicKey(cfg.CryptoKey)
		if err != nil {
			return nil, fmt.Errorf("load HTTP encryption key: %w", err)
		}
		sender.cryptoKey = key
	}
	return sender, nil
}

func (s *httpSender) buffers() *pool.Pool[*bytes.Buffer] {
	s.buffersOnce.Do(func() {
		s.buffersPool = pool.New(func() *bytes.Buffer { return &bytes.Buffer{} })
	})
	return s.buffersPool
}

func (s *httpSender) ServerAddress() string { return s.serverAddress }

func (s *httpSender) SendBatch(ctx context.Context, metrics []models.Metrics) error {
	buffers := s.buffers()
	buf := buffers.Get()
	defer buffers.Put(buf)

	if err := json.NewEncoder(buf).Encode(metrics); err != nil {
		return fmt.Errorf("json encode error: %w", err)
	}
	url := fmt.Sprintf("http://%s/updates", s.serverAddress)
	return s.sendData(ctx, url, buf.Bytes())
}

func (s *httpSender) sendData(ctx context.Context, url string, data []byte) error {
	buffers := s.buffers()
	compressed := buffers.Get()
	defer buffers.Put(compressed)

	gw := gzip.NewWriter(compressed)
	if _, err := gw.Write(data); err != nil {
		return fmt.Errorf("gzip write error: %w", err)
	}
	if err := gw.Close(); err != nil {
		return fmt.Errorf("gzip close error: %w", err)
	}
	body := compressed.Bytes()
	if s.cryptoKey != nil {
		var err error
		body, err = crypto.Encrypt(s.cryptoKey, body)
		if err != nil {
			return fmt.Errorf("encrypt request body: %w", err)
		}
	}

	var hash string
	if s.cfg.Key != "" {
		hash = sign.Compute(data, s.cfg.Key)
	}

	return retry.Do(ctx, isRetriableSendError, s.retryIntervals, func() error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Content-Encoding", "gzip")
		req.Header.Set("Accept-Encoding", "gzip")
		if s.realIP != "" {
			req.Header.Set(realIPHeader, s.realIP)
		}
		if hash != "" {
			req.Header.Set(hashHeader, hash)
		}

		resp, err := s.client.Do(req)
		if err != nil {
			s.logger.Warn("failed to send request", "error", err)
			return err
		}
		defer resp.Body.Close()

		responseBody, err := io.ReadAll(resp.Body)
		if err != nil {
			s.logger.Warn("failed to send request", "error", err)
			return fmt.Errorf("failed to read body: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			s.logger.Warn("bad status code from server", "statusCode", resp.StatusCode, "body", string(responseBody))
			return fmt.Errorf("unexpected status %s", resp.Status)
		}
		return nil
	})
}

func (s *httpSender) Close() error {
	s.client.CloseIdleConnections()
	return nil
}

// isRetriableSendError сообщает, стоит ли повторить отправку: временные сетевые
// ошибки (отказ в соединении, таймаут, DNS) считаются повторяемыми, ответ сервера
// с неуспешным статусом — нет.
func isRetriableSendError(err error) bool {
	_, ok := errors.AsType[net.Error](err)
	return ok
}
