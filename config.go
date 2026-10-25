package goldenpay

import (
	"io"
	"log/slog"
	"time"
)

// GoldenPayConfig holds runtime configuration.
type GoldenPayConfig struct {
	GoldenKey             string        `json:"golden_key"`
	BaseURL               string        `json:"base_url"`
	UserAgent             string        `json:"user_agent"`
	PollInterval          time.Duration `json:"poll_interval"`
	MaxRetries            int           `json:"max_retries"`
	RetryBaseDelay        time.Duration `json:"retry_base_delay"`
	RetryMaxDelay         time.Duration `json:"retry_max_delay"`
	RequestTimeout        time.Duration `json:"request_timeout"`
	MaxConcurrentRequests int           `json:"max_concurrent_requests"`
	Proxy                 string        `json:"proxy,omitempty"`
	StatePath             string        `json:"state_path,omitempty"`
	// Logger receives structured logs about retries, reconnects and polling.
	// nil disables logging.
	Logger *slog.Logger `json:"-"`
}

func DefaultConfig() *GoldenPayConfig {
	return &GoldenPayConfig{
		BaseURL:        "https://funpay.com",
		UserAgent:      "goldenpay/2.0.0",
		PollInterval:   2 * time.Second,
		MaxRetries:     3,
		RetryBaseDelay: 300 * time.Millisecond,
		RetryMaxDelay:  10 * time.Second,
		RequestTimeout: 30 * time.Second,
	}
}

func NewConfig(goldenKey string) *GoldenPayConfig {
	c := DefaultConfig()
	c.GoldenKey = goldenKey
	return c
}

func (c *GoldenPayConfig) Validate() error {
	if c.GoldenKey == "" {
		return newError(ErrMissingGoldenKey, "golden key is required")
	}
	if c.BaseURL == "" {
		c.BaseURL = "https://funpay.com"
	}
	if c.UserAgent == "" {
		c.UserAgent = "goldenpay/2.0.0"
	}
	if c.PollInterval <= 0 {
		c.PollInterval = 2 * time.Second
	}
	if c.MaxRetries < 0 {
		c.MaxRetries = 3
	}
	if c.RetryBaseDelay <= 0 {
		c.RetryBaseDelay = 300 * time.Millisecond
	}
	if c.RetryMaxDelay <= 0 {
		c.RetryMaxDelay = 10 * time.Second
	}
	if c.RequestTimeout <= 0 {
		c.RequestTimeout = 30 * time.Second
	}
	return nil
}

// logger returns the configured logger or a no-op discard logger.
func (c *GoldenPayConfig) logger() *slog.Logger {
	if c.Logger != nil {
		return c.Logger
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
