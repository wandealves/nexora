// Package telemetry configura logs estruturados. Traces e métricas
// (OpenTelemetry) entram aqui na Fase 5.
package telemetry

import (
	"log/slog"
	"os"
)

func NewLogger(env string) *slog.Logger {
	level := slog.LevelInfo
	if env == "development" {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: level})).
		With(slog.String("service", "ai-platform-api"))
}
