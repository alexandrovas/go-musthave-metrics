// Package proto содержит сгенерированные protobuf-типы и gRPC API метрик.
package proto

//go:generate protoc -I=../.. --go_out=../.. --go_opt=module=github.com/alexandrovas/go-musthave-metrics --go_opt=default_api_level=API_OPAQUE --go-grpc_out=../.. --go-grpc_opt=module=github.com/alexandrovas/go-musthave-metrics internal/proto/metrics.proto
