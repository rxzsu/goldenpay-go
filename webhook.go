package goldenpay

import (
	"context"
	"crypto/hmac"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// WebhookConfig for the notification server.
type WebhookConfig struct {
	BindAddr    string // e.g. "127.0.0.1:9090"
	Endpoint    string // e.g. "/webhook"
	Secret      string // HMAC secret (empty = disabled)
	MaxBodySize int64
}

func DefaultWebhookConfig() *WebhookConfig {
	return &WebhookConfig{
		BindAddr:    "127.0.0.1:9090",
		Endpoint:    "/webhook",
		MaxBodySize: 1 << 20, // 1 MB
	}
}

// WebhookPayload carries the raw request context.
type WebhookPayload struct {
	SourceIP string
	Body     json.RawMessage
	Headers  map[string]string
}

type WebhookEventType string

const (
	EventNewOrder   WebhookEventType = "new_order"
	EventNewMessage WebhookEventType = "new_message"
	EventRaw        WebhookEventType = "raw"
)

// WebhookEvent represents a parsed webhook event.
type WebhookEvent struct {
	Type    WebhookEventType
	Payload WebhookPayload

	NewOrder   *NewOrderWebhook
	NewMessage *NewMessageWebhook
}

type NewOrderWebhook struct {
	ID     string  `json:"id"`
	Amount float64 `json:"amount,omitempty"`
}

type NewMessageWebhook struct {
	ChatID string `json:"chat_id"`
	Text   string `json:"text,omitempty"`
}

// WebhookHandler processes incoming webhook events.
type WebhookHandler interface {
	HandleWebhook(event WebhookEvent) error
}

// WebhookServer receives POST notifications.
type WebhookServer struct {
	config  *WebhookConfig
	handler WebhookHandler
	logger  *slog.Logger
}

func NewWebhookServer(config *WebhookConfig, handler WebhookHandler) *WebhookServer {
	return &WebhookServer{config: config, handler: handler, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

// WithLogger sets a structured logger for the server.
func (s *WebhookServer) WithLogger(l *slog.Logger) *WebhookServer {
	if l != nil {
		s.logger = l
	}
	return s
}

// Run serves webhooks until ctx is canceled, then gracefully shuts down.
func (s *WebhookServer) Run(ctx context.Context) error {
	mux := http.NewServeMux()
	mux.HandleFunc(s.config.Endpoint, s.handle)

	addr := s.config.BindAddr
	if addr == "" {
		addr = "127.0.0.1:9090"
	}

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: mux}

	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(listener) }()
	s.logger.Info("webhook server listening", "addr", addr, "endpoint", s.config.Endpoint)

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

// shutdownGrace is how long in-flight webhook requests may finish
// during graceful shutdown.
const shutdownGrace = 5 * time.Second

func (s *WebhookServer) handle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Only POST allowed", http.StatusMethodNotAllowed)
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, s.config.MaxBodySize))
	if err != nil {
		http.Error(w, "Cannot read body", http.StatusBadRequest)
		return
	}

	// HMAC verification
	if s.config.Secret != "" {
		sigHeader := r.Header.Get("X-Signature-256")
		sig, err := hex.DecodeString(sigHeader)
		if err != nil || !hmac.Equal(HMACSHA256([]byte(s.config.Secret), body), sig) {
			http.Error(w, "Invalid signature", http.StatusUnauthorized)
			return
		}
	}

	headers := make(map[string]string)
	for k, v := range r.Header {
		if len(v) > 0 {
			headers[k] = v[0]
		}
	}

	payload := WebhookPayload{
		SourceIP: r.RemoteAddr,
		Body:     body,
		Headers:  headers,
	}

	var typeExtractor struct {
		Type  string `json:"type"`
		Event string `json:"event"`
	}
	_ = json.Unmarshal(body, &typeExtractor)

	eventType := typeExtractor.Type
	if eventType == "" {
		eventType = typeExtractor.Event
	}

	event := WebhookEvent{
		Payload: payload,
	}

	switch eventType {
	case "new_order", "order":
		event.Type = EventNewOrder
		var obj NewOrderWebhook
		if err := json.Unmarshal(body, &obj); err == nil {
			event.NewOrder = &obj
		}
	case "new_message", "message":
		event.Type = EventNewMessage
		var obj NewMessageWebhook
		if err := json.Unmarshal(body, &obj); err == nil {
			event.NewMessage = &obj
		}
	default:
		event.Type = EventRaw
	}

	if err := s.handler.HandleWebhook(event); err != nil {
		s.logger.Warn("webhook handler error", "error", err.Error(), "type", string(event.Type))
	}

	w.WriteHeader(http.StatusOK)
	w.Write([]byte("OK"))
}
