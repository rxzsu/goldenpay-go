# goldenpay-go

Go port of the [goldenpay](https://github.com/rxzsu/goldenpay) Rust SDK for FunPay automation.

## Features

- Context-aware API: every call takes a `context.Context` for cancellation and deadlines
- Automatic retries with exponential backoff, jitter and `Retry-After` support (429 / 5xx)
- Optional structured logging via `log/slog`
- Session-based HTTP client with golden key authentication
- Proxy support
- Order polling + auto-delivery
- Offer management (read, edit, create, delete, undercut)
- Chat messaging via FunPay runner API
- Chat list, chat file upload
- Sold-orders history
- Bulk offer operations (EditAllOffers, ScalePrices)
- Price calculator
- Category tree, filters, subcategories
- Market offer listing (competitor prices)
- Webhook server with HMAC verification
- Offer schedule (activate/deactivate by time)
- State persistence (memory / JSON)
- Delivery automation (inventory, message builder, delivery store)
- Session manager with auto-reconnect on auth errors

## Installation

```sh
go get github.com/rxzsu/goldenpay-go/v2
```

## Quick start

```go
package main

import (
    "context"
    "fmt"
    "log"
    "os"

    "github.com/rxzsu/goldenpay-go/v2"
)

func main() {
    key := os.Getenv("GOLDEN_KEY")
    if key == "" {
        log.Fatal("GOLDEN_KEY is required")
    }

    ctx := context.Background()

    client, err := goldenpay.New(goldenpay.NewConfig(key))
    if err != nil {
        log.Fatal(err)
    }

    session, err := client.Connect(ctx)
    if err != nil {
        log.Fatal(err)
    }

    fmt.Printf("Logged in as %s (ID %d)\n", session.User().Username, session.User().ID)

    orders, _ := session.FetchOrders(ctx)
    for _, o := range orders {
        fmt.Printf("Order %s: %s (%s)\n", o.ID, o.Description, o.Status)
    }

    balance, _ := session.FetchBalance(ctx)
    fmt.Printf("Balance: %.2f\n", balance)
}
```

## Documentation

Full package documentation at [pkg.go.dev/github.com/rxzsu/goldenpay-go/v2](https://pkg.go.dev/github.com/rxzsu/goldenpay-go/v2).

See [cmd/example/main.go](cmd/example/main.go) for a complete example with bot polling.


## Configuration

All methods take a `context.Context` as the first argument. Use it to set
deadlines or cancel in-flight requests:

```go
ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
defer cancel()
orders, err := session.FetchOrders(ctx)
```

Transient failures (network errors, HTTP 429/408/5xx) are retried
automatically with exponential backoff and jitter (configurable via
`MaxRetries`, `RetryBaseDelay`, `RetryMaxDelay`; the `Retry-After` header is
respected). Set `cfg.Logger` to a `*slog.Logger` to observe retries,
reconnects and bot polling.

The client also exposes live counters via `client.Metrics().Snapshot()`
(requests, retries, terminal errors) for monitoring long-running bots.

| Method | Description |
|---|---|
| `FetchOrders(ctx)` | All orders from trade page |
| `FetchOrderPage(ctx, id)` | Full order details (secrets, params, review) |
| `SendMessage(ctx, chatID, text)` | Send chat message |
| `FetchChatMessages(ctx, chatID)` | Get chat messages |
| `FetchMyOffers(ctx, nodeID)` | Your offers in a category |
| `FetchOfferDetails(ctx, nodeID, offerID)` | Current offer field values |
| `EditOffer(ctx, nodeID, offerID, patch)` | Patch an offer |
| `CreateOffer(ctx, nodeID, details)` | Create a new offer |
| `UndercutPrice(ctx, nodeID, offerID, undercutBy, minPrice)` | Auto-price below competition |
| `FetchMarketOffers(ctx, nodeID)` | Competitor offers |
| `CalcPrice(ctx, nodeID, price)` | Price breakdown |
| `FetchCategoryTree(ctx)` | Full category tree |
| `FetchBalance(ctx)` | Account balance |
| `RaiseOffers(ctx, nodeID)` | Raise all offers |
| `FetchChatList(ctx)` | All chat conversations |
| `UploadChatFile(ctx, filename, data)` | Attach a file for chat messages |
| `FetchSoldOrders(ctx)` | Completed sales history |
| `EditAllOffers(ctx, nodeID, patch)` | Apply one patch to every offer |
| `ScalePrices(ctx, nodeID, factor)` | Multiply all offer prices (e.g. 1.1 = +10%) |
| `Ping(ctx)` | Runner heartbeat |

## License

MIT
