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

func (m *SessionManager) CheckConnection(ctx context.Context) bool {
	return m.session.CheckConnection(ctx)
}

func (m *SessionManager) ValidateProxy(ctx context.Context) (bool, error) {
	return m.client.ValidateProxy(ctx)
}

func (m *SessionManager) RotateKey(ctx context.Context, newKey string) error {
	m.client.config.GoldenKey = newKey
	return m.reconnect(ctx)
}

func (m *SessionManager) FetchOrdersWith(ctx context.Context, opts *FetchOrderOptions) ([]OrderInfo, error) {
	var orders []OrderInfo
	err := m.call(ctx, func() error {
		var e error
		orders, e = m.session.FetchOrdersWith(ctx, opts)
		return e
	})
	return orders, err
}

func (m *SessionManager) CalculateStatistics(ctx context.Context, opts *FetchOrderOptions) (*StoreStatistics, error) {
	var stats *StoreStatistics
	err := m.call(ctx, func() error {
		var e error
		stats, e = m.session.CalculateStatistics(ctx, opts)
		return e
	})
	return stats, err
}

func (m *SessionManager) RefundOrder(ctx context.Context, orderID string) (*RunnerResponse, error) {
	var resp *RunnerResponse
	err := m.call(ctx, func() error {
		var e error
		resp, e = m.session.RefundOrder(ctx, orderID)
		return e
	})
	return resp, err
}

func (m *SessionManager) FetchMarketOffers(ctx context.Context, nodeID int64) ([]MarketOffer, error) {
	var offers []MarketOffer
	err := m.call(ctx, func() error {
		var e error
		offers, e = m.session.FetchMarketOffers(ctx, nodeID)
		return e
	})
	return offers, err
}

func (m *SessionManager) FetchOfferDetails(ctx context.Context, nodeID, offerID int64) (*OfferDetails, error) {
	var details *OfferDetails
	err := m.call(ctx, func() error {
		var e error
		details, e = m.session.FetchOfferDetails(ctx, nodeID, offerID)
		return e
	})
	return details, err
}

func (m *SessionManager) EditOfferWith(ctx context.Context, nodeID, offerID int64, builder *OfferEditBuilder) (*OfferSaveResponse, error) {
	return m.EditOffer(ctx, nodeID, offerID, builder.Build())
}

func (m *SessionManager) CreateOffer(ctx context.Context, nodeID int64, details OfferEdit) (*OfferSaveResponse, error) {
	var resp *OfferSaveResponse
	err := m.call(ctx, func() error {
		var e error
		resp, e = m.session.CreateOffer(ctx, nodeID, details)
		return e
	})
	return resp, err
}

func (m *SessionManager) CreateOfferWith(ctx context.Context, nodeID int64, builder *OfferEditBuilder) (*OfferSaveResponse, error) {
	return m.CreateOffer(ctx, nodeID, builder.Build())
}

func (m *SessionManager) DeleteOffer(ctx context.Context, nodeID, offerID int64) error {
	return m.call(ctx, func() error {
		return m.session.DeleteOffer(ctx, nodeID, offerID)
	})
}

func (m *SessionManager) DeactivateAllOffers(ctx context.Context, nodeID int64) error {
	return m.call(ctx, func() error {
		return m.session.DeactivateAllOffers(ctx, nodeID)
	})
}

func (m *SessionManager) DeleteAllOffers(ctx context.Context, nodeID int64) error {
	return m.call(ctx, func() error {
		return m.session.DeleteAllOffers(ctx, nodeID)
	})
}

func (m *SessionManager) UndercutPrice(ctx context.Context, nodeID, offerID int64, undercutBy, minPrice float64) (*OfferSaveResponse, error) {
	var resp *OfferSaveResponse
	err := m.call(ctx, func() error {
		var e error
		resp, e = m.session.UndercutPrice(ctx, nodeID, offerID, undercutBy, minPrice)
		return e
	})
	return resp, err
}

func (m *SessionManager) CalcPrice(ctx context.Context, nodeID int64, price float64) (*PriceCalculation, error) {
	var calc *PriceCalculation
	err := m.call(ctx, func() error {
		var e error
		calc, e = m.session.CalcPrice(ctx, nodeID, price)
		return e
	})
	return calc, err
}

func (m *SessionManager) FetchCategorySubcategories(ctx context.Context, nodeID int64) ([]CategorySubcategory, error) {
	var subs []CategorySubcategory
	err := m.call(ctx, func() error {
		var e error
		subs, e = m.session.FetchCategorySubcategories(ctx, nodeID)
		return e
	})
	return subs, err
}

func (m *SessionManager) FetchCategoryFilters(ctx context.Context, nodeID int64) ([]CategoryFilter, error) {
	var filters []CategoryFilter
	err := m.call(ctx, func() error {
		var e error
		filters, e = m.session.FetchCategoryFilters(ctx, nodeID)
		return e
	})
	return filters, err
}

func (m *SessionManager) FetchCategoryMetadata(ctx context.Context, nodeID int64) ([]CategorySubcategory, []CategoryFilter, error) {
	var subs []CategorySubcategory
	var filters []CategoryFilter
	err := m.call(ctx, func() error {
		var e error
		subs, filters, e = m.session.FetchCategoryMetadata(ctx, nodeID)
		return e
	})
	return subs, filters, err
}

func (m *SessionManager) FetchCategoryTree(ctx context.Context) ([]CategoryNode, error) {
	var nodes []CategoryNode
	err := m.call(ctx, func() error {
		var e error
		nodes, e = m.session.FetchCategoryTree(ctx)
		return e
	})
	return nodes, err
}

func (m *SessionManager) RaiseOffers(ctx context.Context, nodeID int64) (*RaiseOffersResponse, error) {
	var resp *RaiseOffersResponse
	err := m.call(ctx, func() error {
		var e error
		resp, e = m.session.RaiseOffers(ctx, nodeID)
		return e
	})
	return resp, err
}

func (m *SessionManager) LeaveReview(ctx context.Context, orderID string, rating int, text string) (*RunnerResponse, error) {
	var resp *RunnerResponse
	err := m.call(ctx, func() error {
		var e error
		resp, e = m.session.LeaveReview(ctx, orderID, rating, text)
		return e
	})
	return resp, err
}

func (m *SessionManager) ReplyToReview(ctx context.Context, orderID, text string) (*RunnerResponse, error) {
	var resp *RunnerResponse
	err := m.call(ctx, func() error {
		var e error
		resp, e = m.session.ReplyToReview(ctx, orderID, text)
		return e
	})
	return resp, err
}

func (m *SessionManager) FetchProfileReviews(ctx context.Context, userID int64) ([]ProfileReview, error) {
	var reviews []ProfileReview
	err := m.call(ctx, func() error {
		var e error
		reviews, e = m.session.FetchProfileReviews(ctx, userID)
		return e
	})
	return reviews, err
}

func (m *SessionManager) UploadChatFile(ctx context.Context, filename string, data []byte) (*UploadResponse, error) {
	var resp *UploadResponse
	err := m.call(ctx, func() error {
		var e error
		resp, e = m.session.UploadChatFile(ctx, filename, data)
		return e
	})
	return resp, err
}

func (m *SessionManager) Withdraw(ctx context.Context, req *WithdrawRequest) (*RunnerResponse, error) {
	var resp *RunnerResponse
	err := m.call(ctx, func() error {
		var e error
		resp, e = m.session.Withdraw(ctx, req)
		return e
	})
	return resp, err
}

func (m *SessionManager) FetchChatList(ctx context.Context) ([]ChatListItem, error) {
	var chats []ChatListItem
	err := m.call(ctx, func() error {
		var e error
		chats, e = m.session.FetchChatList(ctx)
		return e
	})
	return chats, err
}

func (m *SessionManager) FetchSoldOrders(ctx context.Context) ([]OrderInfo, error) {
	var orders []OrderInfo
	err := m.call(ctx, func() error {
		var e error
		orders, e = m.session.FetchSoldOrders(ctx)
		return e
	})
	return orders, err
}

func (m *SessionManager) EditAllOffers(ctx context.Context, nodeID int64, patch OfferEdit) error {
	return m.call(ctx, func() error {
		return m.session.EditAllOffers(ctx, nodeID, patch)
	})
}

func (m *SessionManager) ScalePrices(ctx context.Context, nodeID int64, factor float64) error {
	return m.call(ctx, func() error {
		return m.session.ScalePrices(ctx, nodeID, factor)
	})
}

func (m *SessionManager) SendMessages(ctx context.Context, messages []ChatMessageRequest) []BatchMessageResult {
	return m.session.SendMessages(ctx, messages)
}

func (m *SessionManager) FetchOrdersBatch(ctx context.Context, orderIDs []string) []BatchOrderResult {
	return m.session.FetchOrdersBatch(ctx, orderIDs)
}
