// Package config carrega a configuração do processo a partir de variáveis de ambiente.
package config

import (
	"errors"
	"fmt"
	"os"
	"time"
)

type Config struct {
	Env             string // development, homologation, production
	HTTPAddr        string
	DatabaseURL     string // role nexora_api (sujeita a RLS)
	RedisAddr       string
	RabbitMQAddr    string // host:porta, usado no readiness
	ShutdownTimeout time.Duration
}

func Load() (Config, error) {
	c := Config{
		Env:             get("NEXORA_ENV", "development"),
		HTTPAddr:        get("HTTP_ADDR", ":8080"),
		DatabaseURL:     os.Getenv("DATABASE_URL"),
		RedisAddr:       get("REDIS_ADDR", "localhost:6379"),
		RabbitMQAddr:    get("RABBITMQ_ADDR", "localhost:5672"),
		ShutdownTimeout: 15 * time.Second,
	}
	if c.DatabaseURL == "" {
		return c, errors.New("DATABASE_URL é obrigatório")
	}
	if v := os.Getenv("SHUTDOWN_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return c, fmt.Errorf("SHUTDOWN_TIMEOUT inválido: %w", err)
		}
		c.ShutdownTimeout = d
	}
	return c, nil
}

func get(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
