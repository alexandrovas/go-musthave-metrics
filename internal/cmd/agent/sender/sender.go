package sender

import (
	"context"
	"fmt"
	"log/slog"
	"net"

	"github.com/alexandrovas/go-musthave-metrics/internal/config"
	"github.com/alexandrovas/go-musthave-metrics/internal/models"
)

// outboundIP определяет локальный IP-адрес, который будет виден серверу как
// источник исходящего соединения.
func outboundIP(serverAddr string) (string, error) {
	conn, err := net.Dial("udp", serverAddr)
	if err != nil {
		return "", fmt.Errorf("dial to determine local IP: %w", err)
	}
	defer conn.Close()

	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok {
		return "", fmt.Errorf("unexpected local address type %T", conn.LocalAddr())
	}
	return addr.IP.String(), nil
}

// Sender описывает отправку пакета метрик выбранным транспортом.
// Адрес сервера и исходящий IP определяются при создании sender;
// Close освобождает принадлежащие ему ресурсы.
type Sender interface {
	ServerAddress() string
	SendBatch(context.Context, []models.Metrics) error
	Close() error
}

// Компиляционная проверка: HTTP- и gRPC-sender реализуют Sender.
var (
	_ Sender = (*httpSender)(nil)
	_ Sender = (*grpcSender)(nil)
)

// New создаёт отправитель, выбранный конфигурацией транспорта.
// Если в конфиге указан gRPC-адрес сервера создаётся gRPC sender,
// в остальных случаях — HTTP sender.
func New(cfg *config.AgentConfig, logger *slog.Logger) (Sender, error) {
	if cfg.GRPCAddress != "" {
		return newGRPCSender(cfg)
	}
	return newHTTPSender(cfg, logger)
}
