package goldenpay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// GoldenPay is the reusable HTTP client.
type GoldenPay struct {
	http    *http.Client
	config  *GoldenPayConfig
	urls    *Urls
	metrics Metrics
}

// Metrics counters, updated atomically by the client. They are safe to read
// concurrently via Snapshot while requests are in flight.
type Metrics struct {
	// Requests counts every HTTP request performed (including retries).
	Requests atomic.Int64
	// Retries counts requests that were re-issued after a transient failure.
	Retries atomic.Int64
	// Errors counts terminal request failures (after exhausting retries).
	Errors atomic.Int64
}

// MetricsSnapshot is an immutable point-in-time copy of the counters.
type MetricsSnapshot struct {
	Requests int64
	Retries  int64
	Errors   int64
}

// Snapshot returns the current counter values.
func (m *Metrics) Snapshot() MetricsSnapshot {
	return MetricsSnapshot{
		Requests: m.Requests.Load(),
		Retries:  m.Retries.Load(),
		Errors:   m.Errors.Load(),
	}
}

// GoldenPaySession is an authenticated session.
type GoldenPaySession struct {
	client      *GoldenPay
	user        *UserInfo
	rateLimiter chan struct{}
}

func New(config *GoldenPayConfig) (*GoldenPay, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	transport := &http.Transport{}
	if config.Proxy != "" {
		proxyURL, err := url.Parse(config.Proxy)
		if err != nil {
			return nil, wrapError(ErrHTTP, "invalid proxy URL", err)
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	return &GoldenPay{
		http: &http.Client{
			Transport: transport,
			Timeout:   config.RequestTimeout,
		},
		config: config,
		urls:   NewUrls(config.BaseURL),
	}, nil
}

// Metrics returns live client counters (requests, retries, errors).
func (c *GoldenPay) Metrics() *Metrics { return &c.metrics }

// Connect authenticates via golden_key cookie and parses UserInfo.
func (c *GoldenPay) Connect(ctx context.Context) (*GoldenPaySession, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.urls.Home(), nil)
	if err != nil {
		return nil, wrapError(ErrHTTP, "connect request", err)
	}
	req.Header.Set("User-Agent", c.config.UserAgent)
	req.Header.Set("Cookie", "golden_key="+c.config.GoldenKey+"; cookie_prefs=1")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, wrapError(ErrHTTP, "connect", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden {
		return nil, newError(ErrUnauthorized, "invalid golden key")
	}

	body, _ := io.ReadAll(resp.Body)

	var phpsessid string
	for _, ck := range resp.Cookies() {
		if ck.Name == "PHPSESSID" {
			phpsessid = ck.Value
			break
		}
	}

	user, err := parseUserFromHome(string(body), phpsessid)
	if err != nil {
		return nil, err
	}

	var limiter chan struct{}
	if c.config.MaxConcurrentRequests > 0 {
		limiter = make(chan struct{}, c.config.MaxConcurrentRequests)
	}
	return &GoldenPaySession{client: c, user: user, rateLimiter: limiter}, nil
}

// ValidateProxy checks if the proxy (if configured) is reachable.
func (c *GoldenPay) ValidateProxy(ctx context.Context) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", c.urls.Home(), nil)
	if err != nil {
		return false, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return false, err
	}
	resp.Body.Close()
	return true, nil
}

func (s *GoldenPaySession) User() *UserInfo          { return s.user }
func (s *GoldenPaySession) Config() *GoldenPayConfig { return s.client.config }
func (s *GoldenPaySession) SetGoldenKey(key string)  { s.client.config.GoldenKey = key }

// CheckConnection pings the home page.
func (s *GoldenPaySession) CheckConnection(ctx context.Context) bool {
	_, err := s.getHTML(ctx, s.client.urls.Home())
	return err == nil
}

// Ping sends a runner heartbeat.
func (s *GoldenPaySession) Ping(ctx context.Context) (*RunnerResponse, error) {
	body, err := s.postForm(ctx, s.client.urls.Runner(), s.runnerPayload(map[string]string{}),
		s.client.urls.Home(), "application/json")
	if err != nil {
		return nil, err
	}
	return parseRunnerResponse(body)
}

// ---------------------------------------------------------------------------
// Orders
// ---------------------------------------------------------------------------

// FetchOrders returns all orders from the trade page.
func (s *GoldenPaySession) FetchOrders(ctx context.Context) ([]OrderInfo, error) {
	html, err := s.getHTML(ctx, s.client.urls.OrdersTrade())
	if err != nil {
		return nil, err
	}
	return parseOrders(html, s.user.ID)
}

// FetchPaidOrders returns only paid orders.
func (s *GoldenPaySession) FetchPaidOrders(ctx context.Context) ([]OrderInfo, error) {
	all, err := s.FetchOrders(ctx)
	if err != nil {
		return nil, err
	}
	var paid []OrderInfo
	for _, o := range all {
		if o.Status == OrderPaid {
			paid = append(paid, o)
		}
	}
	return paid, nil
}

// FetchOrdersWith applies client-side filters.
func (s *GoldenPaySession) FetchOrdersWith(ctx context.Context, opts *FetchOrderOptions) ([]OrderInfo, error) {
	all, err := s.FetchOrders(ctx)
	if err != nil {
		return nil, err
	}
	if opts == nil {
		return all, nil
	}
	var filtered []OrderInfo
	for _, o := range all {
		if opts.Status != nil && o.Status != *opts.Status {
			continue
		}
		if opts.MinAmount != nil && o.Amount < *opts.MinAmount {
			continue
		}
		if opts.MaxAmount != nil && o.Amount > *opts.MaxAmount {
			continue
		}
		if opts.Subcategory != nil && !strings.Contains(strings.ToLower(o.SubcategoryName), strings.ToLower(*opts.Subcategory)) {
			continue
		}
		if opts.BuyerID != nil && o.BuyerID != *opts.BuyerID {
			continue
		}
		if opts.BuyerUsername != nil && !strings.Contains(strings.ToLower(o.BuyerUsername), strings.ToLower(*opts.BuyerUsername)) {
			continue
		}
		if opts.Description != nil && !strings.Contains(strings.ToLower(o.Description), strings.ToLower(*opts.Description)) {
			continue
		}
		filtered = append(filtered, o)
	}
	return filtered, nil
}

// FetchOrderPage returns full order details.
func (s *GoldenPaySession) FetchOrderPage(ctx context.Context, orderID string) (*OrderPage, error) {
	html, err := s.getHTML(ctx, s.client.urls.OrderPage(orderID))
	if err != nil {
		return nil, err
	}
	return parseOrderPage(html, orderID)
}

// RefundOrder refunds an order.
func (s *GoldenPaySession) RefundOrder(ctx context.Context, orderID string) (*RunnerResponse, error) {
	payload := url.Values{}
	payload.Set("csrf_token", s.user.CSRFToken)
	payload.Set("id", orderID)

	body, err := s.postForm(ctx, s.client.urls.OrdersRefund(), payload.Encode(),
		s.client.urls.OrderPage(orderID), "application/json, text/javascript, */*; q=0.01")
	if err != nil {
		return nil, err
	}
	return parseRunnerResponse(body)
}

// CalculateStatistics computes totals from filtered orders.
func (s *GoldenPaySession) CalculateStatistics(ctx context.Context, opts *FetchOrderOptions) (*StoreStatistics, error) {
	orders, err := s.FetchOrdersWith(ctx, opts)
	if err != nil {
		return nil, err
	}
	stats := &StoreStatistics{}
	seen := make(map[int64]string)
	for _, o := range orders {
		stats.OrderCount++
		if _, exists := seen[o.BuyerID]; !exists {
			seen[o.BuyerID] = o.BuyerUsername
			stats.UniqueBuyers++
			stats.BuyerUsernames = append(stats.BuyerUsernames, o.BuyerUsername)
		}
	}
	return stats, nil
}

// ---------------------------------------------------------------------------
// Chat & Messages
// ---------------------------------------------------------------------------

// SendMessage sends a text message to a chat.
func (s *GoldenPaySession) SendMessage(ctx context.Context, chatID, text string) (*RunnerResponse, error) {
	payload := s.runnerPayload(map[string]string{
		"action":  "chat_message",
		"chat_id": chatID,
		"text":    text,
	})
	body, err := s.postForm(ctx, s.client.urls.Runner(), payload, s.client.urls.Home(), "application/json")
	if err != nil {
		return nil, err
	}
	return parseRunnerResponse(body)
}

// FetchChatMessages fetches messages from a chat.
func (s *GoldenPaySession) FetchChatMessages(ctx context.Context, chatID string) ([]ChatMessage, error) {
	payload := s.runnerPayload(map[string]string{
		"request": "false",
		"chat_id": chatID,
	})
	body, err := s.postForm(ctx, s.client.urls.Runner(), payload, s.client.urls.Home(), "application/json")
	if err != nil {
		return nil, err
	}
	return parseChatMessages(chatID, body)
}

// ---------------------------------------------------------------------------
// Offers (own)
// ---------------------------------------------------------------------------

// FetchMyOffers returns the seller's own offers for a category node.
func (s *GoldenPaySession) FetchMyOffers(ctx context.Context, nodeID int64) ([]Offer, error) {
	html, err := s.getHTML(ctx, s.client.urls.LotsTrade(nodeID))
	if err != nil {
		return nil, err
	}
	return parseMyOffers(html, nodeID)
}

// FetchOfferDetails returns current field values for editing.
func (s *GoldenPaySession) FetchOfferDetails(ctx context.Context, nodeID, offerID int64) (*OfferDetails, error) {
	html, err := s.getHTML(ctx, s.client.urls.OfferEdit(nodeID, offerID))
	if err != nil {
		return nil, err
	}
	return parseOfferDetails(html, offerID, nodeID)
}

// EditOffer patches an existing offer.
func (s *GoldenPaySession) EditOffer(ctx context.Context, nodeID, offerID int64, patch OfferEdit) (*OfferSaveResponse, error) {
	current, err := s.FetchOfferDetails(ctx, nodeID, offerID)
	if err != nil {
		return nil, err
	}
	merged := current.Current.Merge(patch)
	return s.saveOffer(ctx, offerID, nodeID, &merged, s.client.urls.OfferEdit(nodeID, offerID))
}

// EditOfferWith applies an offer edit built via OfferEditBuilder.
func (s *GoldenPaySession) EditOfferWith(ctx context.Context, nodeID, offerID int64, builder *OfferEditBuilder) (*OfferSaveResponse, error) {
	return s.EditOffer(ctx, nodeID, offerID, builder.Build())
}

// CreateOffer creates a new offer.
func (s *GoldenPaySession) CreateOffer(ctx context.Context, nodeID int64, details OfferEdit) (*OfferSaveResponse, error) {
	return s.saveOffer(ctx, 0, nodeID, &details, s.client.urls.LotsTrade(nodeID))
}

// CreateOfferWith creates a new offer using an OfferEditBuilder.
func (s *GoldenPaySession) CreateOfferWith(ctx context.Context, nodeID int64, builder *OfferEditBuilder) (*OfferSaveResponse, error) {
	return s.CreateOffer(ctx, nodeID, builder.Build())
}

// DeactivateAllOffers sets active=false for all offers in a node.
func (s *GoldenPaySession) DeactivateAllOffers(ctx context.Context, nodeID int64) error {
	offers, err := s.FetchMyOffers(ctx, nodeID)
	if err != nil {
		return err
	}
	falseVal := false
	for _, o := range offers {
		if o.Active {
			if _, err := s.EditOffer(ctx, nodeID, o.ID, OfferEdit{Active: &falseVal}); err != nil {
				return err
			}
		}
	}
	return nil
}

// DeleteOffer deletes a specific offer by ID.
func (s *GoldenPaySession) DeleteOffer(ctx context.Context, nodeID, offerID int64) error {
	trueVal := true
	_, err := s.EditOffer(ctx, nodeID, offerID, OfferEdit{Deleted: &trueVal})
	return err
}

// DeleteAllOffers deletes all offers in a category.
func (s *GoldenPaySession) DeleteAllOffers(ctx context.Context, nodeID int64) error {
	offers, err := s.FetchMyOffers(ctx, nodeID)
	if err != nil {
		return err
	}
	trueVal := true
	for _, o := range offers {
		if _, err := s.EditOffer(ctx, nodeID, o.ID, OfferEdit{Deleted: &trueVal}); err != nil {
			return err
		}
	}
	return nil
}

// UndercutPrice sets offer price to lowest competitor minus undercut_by.
func (s *GoldenPaySession) UndercutPrice(ctx context.Context, nodeID, offerID int64, undercutBy, minPrice float64) (*OfferSaveResponse, error) {
	market, err := s.FetchMarketOffers(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	var lowest float64
	for i, o := range market {
		if i == 0 || o.Price < lowest {
			lowest = o.Price
		}
	}
	newPrice := lowest - undercutBy
	if newPrice < minPrice {
		newPrice = minPrice
	}
	priceStr := fmt.Sprintf("%.2f", newPrice)
	return s.EditOffer(ctx, nodeID, offerID, OfferEdit{Price: &priceStr})
}

// ---------------------------------------------------------------------------
// Market
// ---------------------------------------------------------------------------

// FetchMarketOffers returns public offers (competitors) on the market page.
func (s *GoldenPaySession) FetchMarketOffers(ctx context.Context, nodeID int64) ([]MarketOffer, error) {
	html, err := s.getHTML(ctx, s.client.urls.LotsPage(nodeID))
	if err != nil {
		return nil, err
	}
	return parseMarketOffers(html, nodeID)
}

// CalcPrice calculates buyer/seller prices and commission.
func (s *GoldenPaySession) CalcPrice(ctx context.Context, nodeID int64, price float64) (*PriceCalculation, error) {
	payload := url.Values{}
	payload.Set("node", fmt.Sprintf("%d", nodeID))
	payload.Set("price", fmt.Sprintf("%.2f", price))
	body, err := s.postForm(ctx, s.client.urls.LotsCalc(), payload.Encode(),
		s.client.urls.LotsPage(nodeID), "application/json")
	if err != nil {
		return nil, err
	}
	return parsePriceCalculation(body, price)
}

// ---------------------------------------------------------------------------
// Categories
// ---------------------------------------------------------------------------

// FetchCategorySubcategories returns subcategory pills from a category page.
func (s *GoldenPaySession) FetchCategorySubcategories(ctx context.Context, nodeID int64) ([]CategorySubcategory, error) {
	html, err := s.getHTML(ctx, s.client.urls.LotsPage(nodeID))
	if err != nil {
		return nil, err
	}
	return parseCategorySubcategories(html)
}

// FetchCategoryFilters returns filter controls from a category page.
func (s *GoldenPaySession) FetchCategoryFilters(ctx context.Context, nodeID int64) ([]CategoryFilter, error) {
	html, err := s.getHTML(ctx, s.client.urls.LotsPage(nodeID))
	if err != nil {
		return nil, err
	}
	return parseCategoryFilters(html)
}

// FetchCategoryTree returns the full marketplace category tree from the home page.
func (s *GoldenPaySession) FetchCategoryTree(ctx context.Context) ([]CategoryNode, error) {
	html, err := s.getHTML(ctx, s.client.urls.Home())
	if err != nil {
		return nil, err
	}
	return parseCategoryTree(html)
}

// FetchCategoryMetadata returns both subcategories and filters for a category in a single page load.
func (s *GoldenPaySession) FetchCategoryMetadata(ctx context.Context, nodeID int64) ([]CategorySubcategory, []CategoryFilter, error) {
	html, err := s.getHTML(ctx, s.client.urls.LotsPage(nodeID))
	if err != nil {
		return nil, nil, err
	}
	subs, err := parseCategorySubcategories(html)
	if err != nil {
		return nil, nil, err
	}
	filters, err := parseCategoryFilters(html)
	if err != nil {
		return nil, nil, err
	}
	return subs, filters, nil
}

// ---------------------------------------------------------------------------
// Account
// ---------------------------------------------------------------------------

// FetchBalance returns the current account balance.
func (s *GoldenPaySession) FetchBalance(ctx context.Context) (float64, error) {
	html, err := s.getHTML(ctx, s.client.urls.Home())
	if err != nil {
		return 0, err
	}
	return parseBalance(html)
}

// RaiseOffers raises all offers in a category.
func (s *GoldenPaySession) RaiseOffers(ctx context.Context, nodeID int64) (*RaiseOffersResponse, error) {
	payload := url.Values{}
	payload.Set("node", fmt.Sprintf("%d", nodeID))
	body, err := s.postForm(ctx, s.client.urls.LotsRaise(), payload.Encode(),
		s.client.urls.LotsPage(nodeID), "application/json")
	if err != nil {
		return nil, err
	}
	return parseRaiseResponse(body)
}

// LeaveReview leaves a review for a buyer.
func (s *GoldenPaySession) LeaveReview(ctx context.Context, orderID string, rating int, text string) (*RunnerResponse, error) {
	payload := url.Values{}
	payload.Set("id", orderID)
	payload.Set("rating", fmt.Sprintf("%d", rating))
	payload.Set("text", text)
	payload.Set("csrf_token", s.user.CSRFToken)
	body, err := s.postForm(ctx, s.client.urls.OrderReview(), payload.Encode(),
		s.client.urls.OrderPage(orderID), "application/json")
	if err != nil {
		return nil, err
	}
	return parseRunnerResponse(body)
}

// ReplyToReview replies to an order review.
func (s *GoldenPaySession) ReplyToReview(ctx context.Context, orderID, text string) (*RunnerResponse, error) {
	payload := url.Values{}
	payload.Set("order_id", orderID)
	payload.Set("text", text)
	body, err := s.postForm(ctx, s.client.urls.ReviewReply(), payload.Encode(),
		s.client.urls.OrderPage(orderID), "application/json")
	if err != nil {
		return nil, err
	}
	return parseRunnerResponse(body)
}

// FetchProfileReviews returns reviews from a user profile.
func (s *GoldenPaySession) FetchProfileReviews(ctx context.Context, userID int64) ([]ProfileReview, error) {
	html, err := s.getHTML(ctx, s.client.urls.Profile(userID))
	if err != nil {
		return nil, err
	}
	return parseProfileReviews(html)
}

// Withdraw initiates a payout.
func (s *GoldenPaySession) Withdraw(ctx context.Context, req *WithdrawRequest) (*RunnerResponse, error) {
	payload := url.Values{}
	payload.Set("currency", req.Currency)
	payload.Set("ext_currency", req.ExtCurrency)
	payload.Set("wallet", req.Wallet)
	payload.Set("amount", fmt.Sprintf("%.2f", req.Amount))
	body, err := s.postForm(ctx, s.client.urls.Withdraw(), payload.Encode(),
		s.client.urls.Home(), "application/json")
	if err != nil {
		return nil, err
	}
	return parseRunnerResponse(body)
}

// ---------------------------------------------------------------------------
// Internal helpers
// ---------------------------------------------------------------------------

func (s *GoldenPaySession) cookieHeader() string {
	cookie := "golden_key=" + s.client.config.GoldenKey + "; cookie_prefs=1"
	if s.user.PHPSessID != "" {
		cookie += "; PHPSESSID=" + s.user.PHPSessID
	}
	return cookie
}

// retryableStatus reports whether a response status is worth retrying.
func retryableStatus(code int) bool {
	return code == http.StatusTooManyRequests || code == http.StatusRequestTimeout || code >= 500
}

// backoffDelay computes the retry delay for an attempt with jitter,
// capped at max. If the server sent Retry-After (seconds), it wins when larger.
func backoffDelay(attempt int, base, max time.Duration, retryAfter string) time.Duration {
	delay := retrySleep(attempt, base)
	if delay > max {
		delay = max
	}
	if secs, err := strconv.Atoi(retryAfter); err == nil && secs > 0 {
		if d := time.Duration(secs) * time.Second; d > delay {
			delay = d
		}
	}
	// full jitter: randomize within [delay/2, delay]
	half := delay / 2
	return half + time.Duration(rand.Int64N(int64(half)+1))
}

// do executes the request with retries on transient failures
// (network errors, 429, 5xx) using exponential backoff with jitter.
func (s *GoldenPaySession) do(ctx context.Context, build func() (*http.Request, error)) (*http.Response, error) {
	if s.rateLimiter != nil {
		select {
		case s.rateLimiter <- struct{}{}:
			defer func() { <-s.rateLimiter }()
		case <-ctx.Done():
			return nil, wrapError(ErrHTTP, "rate limiter canceled", ctx.Err())
		}
	}
	cfg := s.client.config
	var resp *http.Response
	var err error
	for attempt := 0; ; attempt++ {
		req, berr := build()
		if berr != nil {
			return nil, wrapError(ErrHTTP, "build request", berr)
		}
		req = req.WithContext(ctx)

		s.client.metrics.Requests.Add(1)
		if attempt > 0 {
			s.client.metrics.Retries.Add(1)
		}
		resp, err = s.client.http.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				s.client.metrics.Errors.Add(1)
				return nil, wrapError(ErrHTTP, "request canceled", ctx.Err())
			}
			if attempt >= cfg.MaxRetries {
				s.client.metrics.Errors.Add(1)
				return nil, wrapError(ErrHTTP, "request", err)
			}
		} else if !retryableStatus(resp.StatusCode) {
			return resp, nil
		} else if attempt >= cfg.MaxRetries {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			s.client.metrics.Errors.Add(1)
			return nil, wrapError(ErrHTTP, fmt.Sprintf("HTTP %d after %d retries", resp.StatusCode, attempt), nil)
		} else {
			// drain and close before retrying
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}

		delay := backoffDelay(attempt, cfg.RetryBaseDelay, cfg.RetryMaxDelay, retryAfterHeader(resp))
		cfg.logger().Warn("retrying request",
			"attempt", attempt+1,
			"max_retries", cfg.MaxRetries,
			"delay", delay.String(),
			"error", errString(err, resp),
		)
		select {
		case <-ctx.Done():
			return nil, wrapError(ErrHTTP, "request canceled", ctx.Err())
		case <-time.After(delay):
		}
	}
}

func retryAfterHeader(resp *http.Response) string {
	if resp != nil {
		return resp.Header.Get("Retry-After")
	}
	return ""
}

func errString(err error, resp *http.Response) string {
	if err != nil {
		return err.Error()
	}
	if resp != nil {
		return fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return ""
}

func (s *GoldenPaySession) getHTML(ctx context.Context, url string) (string, error) {
	resp, err := s.do(ctx, func() (*http.Request, error) {
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", s.client.config.UserAgent)
		req.Header.Set("Cookie", s.cookieHeader())
		req.Header.Set("Accept", "*/*")
		return req, nil
	})
	if err != nil {
		return "", wrapError(ErrHTTP, "get", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusForbidden {
		io.Copy(io.Discard, resp.Body)
		return "", newError(ErrUnauthorized, "session expired")
	}

	body, _ := io.ReadAll(resp.Body)
	return string(body), nil
}

func (s *GoldenPaySession) postForm(ctx context.Context, url, payload, referer, accept string) (string, error) {
	resp, err := s.do(ctx, func() (*http.Request, error) {
		req, err := http.NewRequest("POST", url, strings.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", s.client.config.UserAgent)
		req.Header.Set("Cookie", s.cookieHeader())
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
		req.Header.Set("Accept", accept)
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		if referer != "" {
			req.Header.Set("Referer", referer)
		}
		return req, nil
	})
	if err != nil {
		return "", wrapError(ErrHTTP, "post", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	return string(body), nil
}

func (s *GoldenPaySession) saveOffer(ctx context.Context, offerID, nodeID int64, edit *OfferEdit, referer string) (*OfferSaveResponse, error) {
	body, err := s.postForm(ctx, s.client.urls.OfferSave(), buildOfferPayload(edit, s.user.CSRFToken, offerID, nodeID),
		referer, "application/json, text/javascript, */*; q=0.01")
	if err != nil {
		return nil, err
	}
	return parseOfferSaveResponse(body)
}

func (s *GoldenPaySession) runnerPayload(extra map[string]string) string {
	v := url.Values{}
	v.Set("action", "chat_message")
	for k, val := range extra {
		v.Set(k, val)
	}
	return v.Encode()
}

// buildOfferPayload builds form-encoded body for offerSave.
func buildOfferPayload(edit *OfferEdit, csrfToken string, offerID, nodeID int64) string {
	v := url.Values{}
	v.Set("csrf_token", csrfToken)
	v.Set("offer_id", fmt.Sprintf("%d", offerID))
	v.Set("node_id", fmt.Sprintf("%d", nodeID))
	setIf := func(key string, val *string) {
		if val != nil {
			v.Set(key, *val)
		}
	}
	setIf("location", edit.Location)
	setIf("fields[quantity]", edit.Quantity)
	setIf("fields[quantity2]", edit.Quantity2)
	setIf("fields[method]", edit.Method)
	setIf("fields[type]", edit.OfferType)
	setIf("server_id", edit.ServerID)
	setIf("fields[desc][ru]", edit.DescriptionRU)
	setIf("fields[desc][en]", edit.DescriptionEN)
	setIf("fields[payment_msg][ru]", edit.PaymentMsgRU)
	setIf("fields[payment_msg][en]", edit.PaymentMsgEN)
	setIf("fields[summary][ru]", edit.SummaryRU)
	setIf("fields[summary][en]", edit.SummaryEN)
	setIf("fields[game]", edit.Game)
	setIf("fields[images]", edit.Images)
	setIf("price", edit.Price)
	if edit.DeactivateAfterSale != nil && *edit.DeactivateAfterSale {
		v.Set("deactivate_after_sale[]", "on")
	}
	if edit.Active != nil && *edit.Active {
		v.Set("active", "on")
	}
	if edit.Deleted != nil && *edit.Deleted {
		v.Set("deleted", "1")
	}
	return v.Encode()
}

// parseRunnerResponse parses the runner JSON response.
func parseRunnerResponse(raw string) (*RunnerResponse, error) {
	var resp struct {
		Success      bool              `json:"success"`
		ErrorMessage string            `json:"error_message"`
		Objects      []json.RawMessage `json:"objects"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return nil, wrapError(ErrParse, "runner response", err)
	}
	r := &RunnerResponse{
		Success:      resp.Success,
		ErrorMessage: resp.ErrorMessage,
	}
	for _, obj := range resp.Objects {
		var typed struct {
			Type string          `json:"type"`
			ID   string          `json:"id"`
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(obj, &typed); err != nil {
			continue
		}
		r.Objects = append(r.Objects, RunnerObject{
			Type: typed.Type,
			ID:   typed.ID,
			Data: typed.Data,
		})
	}
	return r, nil
}

// parseOfferSaveResponse parses the offer save JSON response.
func parseOfferSaveResponse(raw string) (*OfferSaveResponse, error) {
	var resp struct {
		Success bool   `json:"success"`
		Error   string `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return nil, wrapError(ErrParse, "offer save response", err)
	}
	return &OfferSaveResponse{Success: resp.Success, Error: resp.Error}, nil
}

// parseRaiseResponse parses the raise offers JSON response.
func parseRaiseResponse(raw string) (*RaiseOffersResponse, error) {
	var resp struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		return nil, wrapError(ErrParse, "raise response", err)
	}
	return &RaiseOffersResponse{Success: resp.Success, Message: resp.Message}, nil
}

// parsePriceCalculation parses the price calc JSON response.
func parsePriceCalculation(raw string, inputPrice float64) (*PriceCalculation, error) {
	var data map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &data); err != nil {
		return nil, wrapError(ErrParse, "price calc", err)
	}
	pc := &PriceCalculation{
		InputPrice:    inputPrice,
		NumericFields: make(map[string]float64),
	}
	collectNumericFields("", data, pc.NumericFields)
	if v, ok := pc.NumericFields["seller_price"]; ok {
		pc.SellerPrice = &v
	}
	if v, ok := pc.NumericFields["buyer_price"]; ok {
		pc.BuyerPrice = &v
	}
	if v, ok := pc.NumericFields["commission"]; ok {
		pc.Commission = &v
	}
	return pc, nil
}

func collectNumericFields(prefix string, data map[string]interface{}, out map[string]float64) {
	for k, v := range data {
		key := k
		if prefix != "" {
			key = prefix + "_" + k
		}
		switch val := v.(type) {
		case float64:
			out[key] = val
		case map[string]interface{}:
			collectNumericFields(key, val, out)
		}
	}
}

// ---------------------------------------------------------------------------
// Chat list, uploads, sold orders, bulk operations
// ---------------------------------------------------------------------------

// FetchChatList returns all chat conversations from the /chat/ page.
func (s *GoldenPaySession) FetchChatList(ctx context.Context) ([]ChatListItem, error) {
	html, err := s.getHTML(ctx, s.client.urls.ChatList())
	if err != nil {
		return nil, err
	}
	return parseChatList(html)
}

// FetchSoldOrders returns completed sales from the sold-orders page.
func (s *GoldenPaySession) FetchSoldOrders(ctx context.Context) ([]OrderInfo, error) {
	html, err := s.getHTML(ctx, s.client.urls.OrdersSell())
	if err != nil {
		return nil, err
	}
	return parseOrders(html, s.user.ID)
}

// UploadChatFile uploads a file to FunPay storage for attaching to a chat
// message. The returned file identifier can be embedded in message text.
func (s *GoldenPaySession) UploadChatFile(ctx context.Context, filename string, data []byte) (*UploadResponse, error) {
	resp, err := s.do(ctx, func() (*http.Request, error) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		fw, err := w.CreateFormFile("file", filename)
		if err != nil {
			return nil, err
		}
		if _, err := fw.Write(data); err != nil {
			return nil, err
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
		req, err := http.NewRequest("POST", s.client.urls.ChatUpload(), &buf)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", s.client.config.UserAgent)
		req.Header.Set("Cookie", s.cookieHeader())
		req.Header.Set("Accept", "application/json")
		req.Header.Set("X-Requested-With", "XMLHttpRequest")
		req.Header.Set("Referer", s.client.urls.ChatList())
		req.Header.Set("Content-Type", w.FormDataContentType())
		return req, nil
	})
	if err != nil {
		return nil, wrapError(ErrHTTP, "upload", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	var up UploadResponse
	if err := json.Unmarshal(body, &up); err != nil {
		return nil, wrapError(ErrParse, "upload response", err)
	}
	return &up, nil
}

// EditAllOffers applies the same patch to every offer in a category.
// It fetches the offer list first, then edits each one sequentially.
func (s *GoldenPaySession) EditAllOffers(ctx context.Context, nodeID int64, patch OfferEdit) error {
	offers, err := s.FetchMyOffers(ctx, nodeID)
	if err != nil {
		return err
	}
	for _, o := range offers {
		if _, err := s.EditOffer(ctx, nodeID, o.ID, patch); err != nil {
			return wrapError(ErrDelivery, fmt.Sprintf("edit offer %d", o.ID), err)
		}
	}
	return nil
}

// ScalePrices multiplies the price of every offer in a category by factor
// (e.g. 1.1 = +10%), with optional rounding to 2 decimal places.
func (s *GoldenPaySession) ScalePrices(ctx context.Context, nodeID int64, factor float64) error {
	if factor <= 0 {
		return newError(ErrDelivery, "price factor must be positive")
	}
	offers, err := s.FetchMyOffers(ctx, nodeID)
	if err != nil {
		return err
	}
	for _, o := range offers {
		newPrice := fmt.Sprintf("%.2f", o.Price*factor)
		if _, err := s.EditOffer(ctx, nodeID, o.ID, OfferEdit{Price: &newPrice}); err != nil {
			return wrapError(ErrDelivery, fmt.Sprintf("scale price of offer %d", o.ID), err)
		}
	}
	return nil
}

// ChatMessageRequest represents a single message in a SendMessages batch.
type ChatMessageRequest struct {
	ChatID string
	Text   string
}

// BatchMessageResult holds the outcome for a single message in SendMessages.
type BatchMessageResult struct {
	Response *RunnerResponse
	Err      error
}

// SendMessages sends chat messages to multiple dialogs concurrently, preserving input order.
func (s *GoldenPaySession) SendMessages(ctx context.Context, messages []ChatMessageRequest) []BatchMessageResult {
	results := make([]BatchMessageResult, len(messages))
	var wg sync.WaitGroup
	for i, msg := range messages {
		wg.Add(1)
		go func(idx int, req ChatMessageRequest) {
			defer wg.Done()
			resp, err := s.SendMessage(ctx, req.ChatID, req.Text)
			results[idx] = BatchMessageResult{Response: resp, Err: err}
		}(i, msg)
	}
	wg.Wait()
	return results
}

// BatchOrderResult holds the outcome for a single order in FetchOrdersBatch.
type BatchOrderResult struct {
	Order *OrderPage
	Err   error
}

// FetchOrdersBatch fetches multiple order pages concurrently, preserving input order.
func (s *GoldenPaySession) FetchOrdersBatch(ctx context.Context, orderIDs []string) []BatchOrderResult {
	results := make([]BatchOrderResult, len(orderIDs))
	var wg sync.WaitGroup
	for i, id := range orderIDs {
		wg.Add(1)
		go func(idx int, oid string) {
			defer wg.Done()
			page, err := s.FetchOrderPage(ctx, oid)
			results[idx] = BatchOrderResult{Order: page, Err: err}
		}(i, id)
	}
	wg.Wait()
	return results
}
