package goldenpay

import "context"

// SessionManager wraps GoldenPaySession with auto-reconnect on auth errors.
type SessionManager struct {
	client     *GoldenPay
	session    *GoldenPaySession
	maxRetries int
}

func NewSessionManager(client *GoldenPay) *SessionManager {
	return &SessionManager{client: client, maxRetries: 3}
}

func (m *SessionManager) Start(ctx context.Context) error {
	s, err := m.client.Connect(ctx)
	if err != nil {
		return err
	}
	m.session = s
	return nil
}

func (m *SessionManager) Session() *GoldenPaySession { return m.session }

func (m *SessionManager) reconnect(ctx context.Context) error {
	m.client.config.logger().Info("reconnecting session")
	s, err := m.client.Connect(ctx)
	if err != nil {
		return err
	}
	m.session = s
	return nil
}

func (m *SessionManager) call(ctx context.Context, fn func() error) error {
	for attempt := 0; attempt <= m.maxRetries; attempt++ {
		err := fn()
		if err == nil {
			return nil
		}
		if IsAuthError(err) && attempt < m.maxRetries {
			if rerr := m.reconnect(ctx); rerr != nil {
				return rerr
			}
			continue
		}
		return err
	}
	return nil
}

// IsAuthError checks if the underlying error is an authentication error.
func IsAuthError(err error) bool {
	if err == nil {
		return false
	}
	e, ok := err.(*GoldenPayError)
	return ok && e.Kind == ErrUnauthorized
}

// Convenience methods for common SessionManager -> Session calls.

func (m *SessionManager) FetchOrders(ctx context.Context) ([]OrderInfo, error) {
	var orders []OrderInfo
	err := m.call(ctx, func() error {
		var e error
		orders, e = m.session.FetchOrders(ctx)
		return e
	})
	return orders, err
}

func (m *SessionManager) FetchPaidOrders(ctx context.Context) ([]OrderInfo, error) {
	var orders []OrderInfo
	err := m.call(ctx, func() error {
		var e error
		orders, e = m.session.FetchPaidOrders(ctx)
		return e
	})
	return orders, err
}

func (m *SessionManager) FetchOrderPage(ctx context.Context, id string) (*OrderPage, error) {
	var page *OrderPage
	err := m.call(ctx, func() error {
		var e error
		page, e = m.session.FetchOrderPage(ctx, id)
		return e
	})
	return page, err
}

func (m *SessionManager) SendMessage(ctx context.Context, chatID, text string) (*RunnerResponse, error) {
	var resp *RunnerResponse
	err := m.call(ctx, func() error {
		var e error
		resp, e = m.session.SendMessage(ctx, chatID, text)
		return e
	})
	return resp, err
}

func (m *SessionManager) FetchChatMessages(ctx context.Context, chatID string) ([]ChatMessage, error) {
	var msgs []ChatMessage
	err := m.call(ctx, func() error {
		var e error
		msgs, e = m.session.FetchChatMessages(ctx, chatID)
		return e
	})
	return msgs, err
}

func (m *SessionManager) EditOffer(ctx context.Context, nodeID, offerID int64, patch OfferEdit) (*OfferSaveResponse, error) {
	var resp *OfferSaveResponse
	err := m.call(ctx, func() error {
		var e error
		resp, e = m.session.EditOffer(ctx, nodeID, offerID, patch)
		return e
	})
	return resp, err
}

func (m *SessionManager) FetchMyOffers(ctx context.Context, nodeID int64) ([]Offer, error) {
	var offers []Offer
	err := m.call(ctx, func() error {
		var e error
		offers, e = m.session.FetchMyOffers(ctx, nodeID)
		return e
	})
	return offers, err
}

func (m *SessionManager) Ping(ctx context.Context) (*RunnerResponse, error) {
	var resp *RunnerResponse
	err := m.call(ctx, func() error {
		var e error
		resp, e = m.session.Ping(ctx)
		return e
	})
	return resp, err
}

func (m *SessionManager) FetchBalance(ctx context.Context) (float64, error) {
	var bal float64
	err := m.call(ctx, func() error {
		var e error
		bal, e = m.session.FetchBalance(ctx)
		return e
	})
	return bal, err
}
