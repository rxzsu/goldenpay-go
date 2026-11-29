package goldenpay

import (
	"context"
	"log/slog"
	"strings"
	"time"
)

// BotOptions configures the bot.
type BotOptions struct {
	IgnoreOwnMessages        bool
	EmitMessagesForNewOrders bool
	AutoWelcomeMessage       string
	AutoRaiseNodes           []int64
	AutoRaiseInterval        time.Duration
	SleepScheduleStart       int
	SleepScheduleEnd         int
	SleepNodeOffers          [][2]int64 // (node_id, offer_id) pairs
}

func DefaultBotOptions() BotOptions {
	return BotOptions{
		IgnoreOwnMessages:        true,
		EmitMessagesForNewOrders: true,
	}
}

// AutoReplyRule defines an automatic chat reply when an incoming message matches Pattern.
type AutoReplyRule struct {
	Pattern string
	Exact   bool
	Reply   string
}

func (r AutoReplyRule) matches(text string) bool {
	if r.Pattern == "" {
		return false
	}
	if r.Exact {
		return strings.EqualFold(strings.TrimSpace(text), strings.TrimSpace(r.Pattern))
	}
	return strings.Contains(strings.ToLower(text), strings.ToLower(r.Pattern))
}

// GoldenPayBot polls for new orders and messages.
type GoldenPayBot struct {
	session          *GoldenPaySession
	options          BotOptions
	store            StateStore
	seen             *EventStream
	scheduler        *OfferScheduler
	concurrencyLimit int
	deliveryService  *DeliveryService
	deliveryMatcher  ProductMatcher
	deliveryStore    DeliveryStore
	deliveryBuilder  *DeliveryMessageBuilder
	autoReplies      []AutoReplyRule
	autoReviewRating int
	autoReviewText   string
}

// EventStream tracks seen orders/messages for dedup.
type EventStream struct {
	SeenOrders   map[string]struct{}
	SeenMessages map[string]int64
}

func NewBot(session *GoldenPaySession) *GoldenPayBot {
	return &GoldenPayBot{
		session:          session,
		options:          DefaultBotOptions(),
		store:            NewMemoryStateStore(),
		concurrencyLimit: 5,
		seen: &EventStream{
			SeenOrders:   make(map[string]struct{}),
			SeenMessages: make(map[string]int64),
		},
	}
}

func (b *GoldenPayBot) WithStore(store StateStore) *GoldenPayBot {
	b.store = store
	return b
}

func (b *GoldenPayBot) WithOptions(opts BotOptions) *GoldenPayBot {
	b.options = opts
	return b
}

// WithScheduler attaches an OfferScheduler evaluated on each polling tick.
func (b *GoldenPayBot) WithScheduler(scheduler *OfferScheduler) *GoldenPayBot {
	b.scheduler = scheduler
	return b
}

// WithAutoRaise enables periodic offer raising for the given node IDs.
func (b *GoldenPayBot) WithAutoRaise(nodeIDs []int64, interval time.Duration) *GoldenPayBot {
	b.options.AutoRaiseNodes = nodeIDs
	b.options.AutoRaiseInterval = interval
	return b
}

// WithWelcomeMessage sets an automatic chat reply sent when a new order arrives.
func (b *GoldenPayBot) WithWelcomeMessage(message string) *GoldenPayBot {
	b.options.AutoWelcomeMessage = message
	return b
}

// WithSleepSchedule configures hours during which the listed (nodeID, offerID) pairs are deactivated.
func (b *GoldenPayBot) WithSleepSchedule(startHour, endHour int, nodeOffers [][2]int64) *GoldenPayBot {
	b.options.SleepScheduleStart = startHour
	b.options.SleepScheduleEnd = endHour
	b.options.SleepNodeOffers = nodeOffers
	return b
}

// WithConcurrencyLimit sets the maximum number of concurrent chat fetches per poll (default: 5).
func (b *GoldenPayBot) WithConcurrencyLimit(maxConcurrent int) *GoldenPayBot {
	if maxConcurrent > 0 {
		b.concurrencyLimit = maxConcurrent
	}
	return b
}

// WithAutoDelivery attaches an automatic delivery pipeline for newly detected paid orders.
func (b *GoldenPayBot) WithAutoDelivery(
	service *DeliveryService,
	matcher ProductMatcher,
	store DeliveryStore,
	builder *DeliveryMessageBuilder,
) *GoldenPayBot {
	b.deliveryService = service
	b.deliveryMatcher = matcher
	b.deliveryStore = store
	b.deliveryBuilder = builder
	return b
}

// WithAutoReplies configures automatic chat replies for incoming messages matching any rule.
func (b *GoldenPayBot) WithAutoReplies(rules []AutoReplyRule) *GoldenPayBot {
	b.autoReplies = rules
	return b
}

// WithAutoReview configures automatic buyer reviews when a closed order is detected.
func (b *GoldenPayBot) WithAutoReview(rating int, text string) *GoldenPayBot {
	b.autoReviewRating = rating
	b.autoReviewText = text
	return b
}

func (b *GoldenPayBot) log() *slog.Logger { return b.session.Config().logger() }

func (b *GoldenPayBot) LoadState() error {
	state, err := b.store.Load()
	if err != nil {
		return err
	}
	for _, id := range state.SeenOrders {
		b.seen.SeenOrders[id] = struct{}{}
	}
	for k, v := range state.SeenMessages {
		b.seen.SeenMessages[k] = v
	}
	return nil
}

func (b *GoldenPayBot) SaveState() error {
	state := &BotState{SeenMessages: b.seen.SeenMessages}
	for id := range b.seen.SeenOrders {
		state.SeenOrders = append(state.SeenOrders, id)
	}
	return b.store.Save(state)
}

// ShouldEmitOrder returns true if the order is new (not yet seen).
func (s *EventStream) ShouldEmitOrder(id string) bool {
	if _, ok := s.SeenOrders[id]; ok {
		return false
	}
	s.SeenOrders[id] = struct{}{}
	return true
}

// ShouldEmitMessage checks if a message is new and passes the filter.
func (s *EventStream) ShouldEmitMessage(msg ChatMessage, filter *MessageFilter) bool {
	if filter != nil && filter.IgnoreAuthorID != 0 && msg.AuthorID == filter.IgnoreAuthorID {
		return false
	}
	lastID, ok := s.SeenMessages[msg.ChatID]
	if ok && msg.ID <= lastID {
		return false
	}
	s.SeenMessages[msg.ChatID] = msg.ID
	return true
}

// Bootstrap fetches all current orders and messages to seed seen state.
func (b *GoldenPayBot) Bootstrap(ctx context.Context) error {
	orders, err := b.session.FetchOrders(ctx)
	if err != nil {
		return err
	}
	for _, o := range orders {
		b.seen.SeenOrders[o.ID] = struct{}{}
		if o.Status == OrderPaid && o.ChatID != "" {
			messages, err := b.session.FetchChatMessages(ctx, o.ChatID)
			if err != nil {
				continue
			}
			for _, m := range messages {
				if m.ID > b.seen.SeenMessages[o.ChatID] {
					b.seen.SeenMessages[o.ChatID] = m.ID
				}
			}
		}
	}
	return b.SaveState()
}

func (b *GoldenPayBot) Run(ctx context.Context, handler func(GoldenPayEvent) error) error {
	interval := b.session.Config().PollInterval
	sleepState := -1
	var lastRaise time.Time

	if err := b.LoadState(); err != nil {
		b.log().Warn("failed to load state", "error", err.Error())
	}

	for {
		select {
		case <-ctx.Done():
			b.SaveState()
			return nil
		default:
		}

		// Scheduler transitions
		if b.scheduler != nil {
			for _, tr := range b.scheduler.Poll(time.Now()) {
				offers, err := b.session.FetchMyOffers(ctx, tr.Entry.Group.NodeID)
				if err != nil {
					b.log().Error("scheduler: fetch offers failed",
						"node_id", tr.Entry.Group.NodeID, "error", err.Error())
					continue
				}
				active := tr.ShouldBeActive
				for _, o := range offers {
					if tr.Entry.Group.ActiveOnly && o.Active == active {
						continue
					}
					if _, err := b.session.EditOffer(ctx, tr.Entry.Group.NodeID, o.ID, OfferEdit{Active: &active}); err != nil {
						b.log().Error("scheduler: offer toggle failed",
							"node_id", tr.Entry.Group.NodeID, "offer_id", o.ID, "error", err.Error())
					}
				}
			}
		}

		// Auto-raise
		if len(b.options.AutoRaiseNodes) > 0 {
			raiseInterval := b.options.AutoRaiseInterval
			if raiseInterval <= 0 {
				raiseInterval = 2 * time.Hour
			}
			if lastRaise.IsZero() || time.Since(lastRaise) >= raiseInterval {
				lastRaise = time.Now()
				for _, nodeID := range b.options.AutoRaiseNodes {
					if _, err := b.session.RaiseOffers(ctx, nodeID); err != nil {
						b.log().Warn("auto-raise failed", "node_id", nodeID, "error", err.Error())
					}
				}
			}
		}

		// Sleep schedule
		if b.options.SleepNodeOffers != nil {
			now := time.Now()
			h := now.Hour()
			inWindow := b.options.SleepScheduleStart <= h && h < b.options.SleepScheduleEnd
			if b.options.SleepScheduleStart > b.options.SleepScheduleEnd {
				inWindow = h >= b.options.SleepScheduleStart || h < b.options.SleepScheduleEnd
			}
			target := 0
			if inWindow {
				target = 1
			}
			if sleepState != target {
				sleepState = target
				active := !inWindow
				for _, pair := range b.options.SleepNodeOffers {
					if _, err := b.session.EditOffer(ctx, pair[0], pair[1], OfferEdit{Active: &active}); err != nil {
						b.log().Error("sleep schedule: offer toggle failed",
							"node_id", pair[0], "offer_id", pair[1], "error", err.Error())
					}
				}
			}
		}

		events, err := b.pollOnce(ctx)
		if err != nil {
			b.log().Warn("poll error", "error", err.Error())
		} else {
			for _, ev := range events {
				if ev.NewOrder != nil && b.options.AutoWelcomeMessage != "" && ev.NewOrder.ChatID != "" {
					if _, err := b.session.SendMessage(ctx, ev.NewOrder.ChatID, b.options.AutoWelcomeMessage); err != nil {
						b.log().Warn("auto-welcome message failed",
							"order_id", ev.NewOrder.ID, "error", err.Error())
					}
				}
				if ev.NewOrder != nil && ev.NewOrder.Status == OrderPaid && b.deliveryService != nil && b.deliveryMatcher != nil && b.deliveryStore != nil {
					builder := b.deliveryBuilder
					if builder == nil {
						builder = NewDeliveryMessageBuilder()
					}
					messenger := &SessionMessenger{Session: b.session}
					if res, err := b.deliveryService.ProcessPaidOrder(ctx, b.deliveryMatcher, b.deliveryStore, messenger, builder, ev.NewOrder); err != nil {
						b.log().Warn("auto-delivery skipped or failed",
							"order_id", ev.NewOrder.ID, "error", err.Error())
					} else {
						b.log().Info("auto-delivered order",
							"order_id", ev.NewOrder.ID, "product", res.Delivery.ProductKey)
					}
				}
				if ev.NewOrder != nil && ev.NewOrder.Status == OrderClosed && b.autoReviewRating > 0 {
					if _, err := b.session.LeaveReview(ctx, ev.NewOrder.ID, b.autoReviewRating, b.autoReviewText); err != nil {
						b.log().Warn("auto-review failed",
							"order_id", ev.NewOrder.ID, "error", err.Error())
					}
				}
				if ev.NewMessage != nil && len(b.autoReplies) > 0 && ev.NewMessage.AuthorID != b.session.User().ID {
					for _, rule := range b.autoReplies {
						if rule.matches(ev.NewMessage.Text) {
							if _, err := b.session.SendMessage(ctx, ev.NewMessage.ChatID, rule.Reply); err != nil {
								b.log().Warn("auto-reply failed",
									"chat_id", ev.NewMessage.ChatID, "error", err.Error())
							}
							break
						}
					}
				}
				if err := handler(ev); err != nil {
					b.log().Warn("event handler error", "error", err.Error())
				}
			}
		}

		select {
		case <-ctx.Done():
			b.SaveState()
			return nil
		case <-time.After(interval):
		}
	}
}

func (b *GoldenPayBot) pollOnce(ctx context.Context) ([]GoldenPayEvent, error) {
	events := []GoldenPayEvent{}
	emitChats := []string{}
	markChats := []string{}
	filter := &MessageFilter{}
	if b.options.IgnoreOwnMessages {
		filter.IgnoreAuthorID = b.session.User().ID
	}

	// 1. Fetch orders
	orders, err := b.session.FetchOrders(ctx)
	if err != nil {
		return nil, err
	}

	for _, o := range orders {
		seen := b.seen.ShouldEmitOrder(o.ID)
		if seen {
			events = append(events, GoldenPayEvent{NewOrder: &o})
		}
		if seen && !b.options.EmitMessagesForNewOrders {
			markChats = append(markChats, o.ChatID)
		} else if o.ChatID != "" {
			emitChats = append(emitChats, o.ChatID)
		}
	}

	// 2. Fetch chat messages (concurrently, bounded by concurrencyLimit)
	type chatResult struct {
		chatID   string
		messages []ChatMessage
		err      error
	}
	ch := make(chan chatResult, len(emitChats))
	var sem chan struct{}
	if b.concurrencyLimit > 0 {
		sem = make(chan struct{}, b.concurrencyLimit)
	}
	for _, cid := range emitChats {
		go func(cid string) {
			if sem != nil {
				sem <- struct{}{}
				defer func() { <-sem }()
			}
			msgs, err := b.session.FetchChatMessages(ctx, cid)
			ch <- chatResult{cid, msgs, err}
		}(cid)
	}
	for range emitChats {
		r := <-ch
		if r.err != nil {
			continue
		}
		for _, m := range r.messages {
			if b.seen.ShouldEmitMessage(m, filter) {
				events = append(events, GoldenPayEvent{NewMessage: &m})
			}
		}
	}

	// 3. Mark chats without emitting
	for _, cid := range markChats {
		msgs, err := b.session.FetchChatMessages(ctx, cid)
		if err != nil {
			continue
		}
		for _, m := range msgs {
			if m.ID > b.seen.SeenMessages[cid] {
				b.seen.SeenMessages[cid] = m.ID
			}
		}
	}

	// 4. Persist state
	if err := b.SaveState(); err != nil {
		b.log().Warn("failed to save state", "error", err.Error())
	}

	return events, nil
}
