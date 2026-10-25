package goldenpay

import (
	"context"
	"log/slog"
	"time"
)

// BotOptions configures the bot.
type BotOptions struct {
	IgnoreOwnMessages        bool
	EmitMessagesForNewOrders bool
	AutoWelcomeMessage       string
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

// GoldenPayBot polls for new orders and messages.
type GoldenPayBot struct {
	session *GoldenPaySession
	options BotOptions
	store   StateStore
	seen    *EventStream
}

// EventStream tracks seen orders/messages for dedup.
type EventStream struct {
	SeenOrders   map[string]struct{}
	SeenMessages map[string]int64
}

func NewBot(session *GoldenPaySession) *GoldenPayBot {
	return &GoldenPayBot{
		session: session,
		options: DefaultBotOptions(),
		store:   NewMemoryStateStore(),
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

	// 2. Fetch chat messages (concurrently)
	type chatResult struct {
		chatID   string
		messages []ChatMessage
		err      error
	}
	ch := make(chan chatResult, len(emitChats))
	for _, cid := range emitChats {
		go func(cid string) {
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
