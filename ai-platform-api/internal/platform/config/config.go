// Package config carrega a configuração do processo a partir de variáveis de ambiente.
package config

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env             string // development, homologation, production
	HTTPAddr        string
	DatabaseURL     string // role nexora_api (sujeita a RLS)
	RedisAddr       string
	RabbitMQURL     string // amqp://usuário:senha@host:porta/vhost
	RabbitMQAddr    string // host:porta (do RABBITMQ_URL), usado no readiness
	ShutdownTimeout time.Duration

	JWTPrivateKeyPEM []byte // Ed25519 PKCS#8 (JWT_PRIVATE_KEY em base64)
	JWTKeyID         string
	AccessTokenTTL   time.Duration
	RefreshTokenTTL  time.Duration
	CookieSecure     bool
	AllowedOrigins   []string
	TrustedProxies   []netip.Prefix

	// Chaves AES-256 das credenciais por key_id; CredentialsKeyID cifra, as
	// demais (CREDENTIALS_OLD_KEYS) só decifram, para permitir rotação.
	CredentialsKeys      map[string][]byte
	CredentialsKeyID     string
	ProviderAllowedHosts []string // host:porta internos liberados (ex.: ollama:11434)

	// Chave Ed25519 do context token enviado ao engine, separada da do login
	// (ENGINE_CONTEXT_PRIVATE_KEY em base64); o engine só tem a pública.
	EngineContextKeyPEM []byte
	DispatchInterval    time.Duration

	// Embeddings da plataforma (Ollama /api/embed), os mesmos do engine.
	EmbeddingsURL   string
	EmbeddingsModel string

	// sandbox-runner (arquivos dos agentes). Vazio: a tela Arquivos responde 503.
	RunnerURL   string
	RunnerToken string
}

func Load() (Config, error) {
	c := Config{
		Env:         get("NEXORA_ENV", "development"),
		HTTPAddr:    get("HTTP_ADDR", ":8080"),
		DatabaseURL: os.Getenv("DATABASE_URL"),
		RedisAddr:   get("REDIS_ADDR", "localhost:6379"),
		RabbitMQURL: get("RABBITMQ_URL", "amqp://guest:guest@localhost:5672/"),
		JWTKeyID:    get("JWT_KEY_ID", "k1"),

		CredentialsKeyID:     get("CREDENTIALS_KEY_ID", "c1"),
		CredentialsKeys:      map[string][]byte{},
		ProviderAllowedHosts: list("PROVIDER_ALLOWED_HOSTS"),
		EmbeddingsURL:        get("EMBEDDINGS_URL", "http://localhost:11434"),
		EmbeddingsModel:      get("EMBEDDINGS_MODEL", "bge-m3"),
		RunnerURL:            get("RUNNER_URL", "http://localhost:8100"),
		RunnerToken:          os.Getenv("RUNNER_TOKEN"),
	}
	var errs []error
	if c.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL é obrigatório"))
	}

	key := os.Getenv("JWT_PRIVATE_KEY")
	if key == "" {
		errs = append(errs, errors.New("JWT_PRIVATE_KEY é obrigatório (PEM Ed25519 em base64; veja `make env`)"))
	} else if pem, err := base64.StdEncoding.DecodeString(key); err != nil {
		errs = append(errs, fmt.Errorf("JWT_PRIVATE_KEY não é base64 válido: %w", err))
	} else {
		c.JWTPrivateKeyPEM = pem
	}

	if key := os.Getenv("CREDENTIALS_KEY"); key == "" {
		errs = append(errs, errors.New("CREDENTIALS_KEY é obrigatório (32 bytes em base64; veja `make env`)"))
	} else if raw, err := base64.StdEncoding.DecodeString(key); err != nil || len(raw) != 32 {
		errs = append(errs, errors.New("CREDENTIALS_KEY precisa ser base64 de 32 bytes"))
	} else {
		c.CredentialsKeys[c.CredentialsKeyID] = raw
	}
	for _, entry := range list("CREDENTIALS_OLD_KEYS") {
		id, key, ok := strings.Cut(entry, ":")
		raw, err := base64.StdEncoding.DecodeString(key)
		if !ok || id == "" || err != nil || len(raw) != 32 {
			errs = append(errs, errors.New("CREDENTIALS_OLD_KEYS: use key_id:base64 (32 bytes), separados por vírgula"))
			continue
		}
		if _, dup := c.CredentialsKeys[id]; dup {
			errs = append(errs, fmt.Errorf("CREDENTIALS_OLD_KEYS: key_id %q repetido", id))
			continue
		}
		c.CredentialsKeys[id] = raw
	}

	if u, err := url.Parse(c.RabbitMQURL); err != nil || (u.Scheme != "amqp" && u.Scheme != "amqps") || u.Host == "" {
		errs = append(errs, errors.New("RABBITMQ_URL inválido (use amqp://usuário:senha@host:porta/)"))
	} else {
		c.RabbitMQAddr = u.Host
		if u.Port() == "" {
			c.RabbitMQAddr = net.JoinHostPort(u.Hostname(), "5672")
		}
	}

	if key := os.Getenv("ENGINE_CONTEXT_PRIVATE_KEY"); key == "" {
		errs = append(errs, errors.New("ENGINE_CONTEXT_PRIVATE_KEY é obrigatório (PEM Ed25519 em base64; veja `make env`)"))
	} else if pem, err := base64.StdEncoding.DecodeString(key); err != nil {
		errs = append(errs, fmt.Errorf("ENGINE_CONTEXT_PRIVATE_KEY não é base64 válido: %w", err))
	} else {
		c.EngineContextKeyPEM = pem
	}

	c.ShutdownTimeout = duration("SHUTDOWN_TIMEOUT", 15*time.Second, &errs)
	c.DispatchInterval = duration("DISPATCH_INTERVAL", 5*time.Second, &errs)
	c.AccessTokenTTL = duration("ACCESS_TOKEN_TTL", 15*time.Minute, &errs)
	c.RefreshTokenTTL = duration("REFRESH_TOKEN_TTL", 30*24*time.Hour, &errs)

	secure, err := strconv.ParseBool(get("COOKIE_SECURE", "true"))
	if err != nil {
		errs = append(errs, fmt.Errorf("COOKIE_SECURE inválido: %w", err))
	}
	c.CookieSecure = secure

	c.AllowedOrigins = list("ALLOWED_ORIGINS")
	for _, p := range list("TRUSTED_PROXIES") {
		prefix, err := netip.ParsePrefix(p)
		if err != nil {
			errs = append(errs, fmt.Errorf("TRUSTED_PROXIES: %q não é um CIDR: %w", p, err))
			continue
		}
		c.TrustedProxies = append(c.TrustedProxies, prefix)
	}
	return c, errors.Join(errs...)
}

func get(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func duration(key string, def time.Duration, errs *[]error) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		*errs = append(*errs, fmt.Errorf("%s inválido: %q", key, v))
		return def
	}
	return d
}

func list(key string) []string {
	var out []string
	for _, v := range strings.Split(os.Getenv(key), ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}
