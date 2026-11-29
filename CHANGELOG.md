# Changelog

All notable changes to this project will be documented in this file.

## [2.1.1] - 2026-11-29
### Fixed
* **Go Module v2 Path**: Updated `go.mod`, `cmd/` examples, and `README.md` to `github.com/rxzsu/goldenpay-go/v2` for Semantic Import Versioning compatibility with `proxy.golang.org` and `pkg.go.dev`.

## [2.1.0] - 2026-11-29
### Fixed
* **Category Tree**: `FetchCategoryTree` and `Urls.LotsHome()` now request `/` (`Home()`) instead of `/lots/` (404).
* **Category Parser**: Fixed infinite recursion in `buildCategoryNode` when parsing nested `.cat-item` nodes.
* **Atomic State Persistence**: `JSONStateStore.Save` now writes via temporary file + `os.Rename` and ensures parent directories exist.
* **README**: Updated Quick Start examples to pass `context.Context`.

### Added
* **Rate Limiter**: Wired `GoldenPayConfig.MaxConcurrentRequests` semaphore into `GoldenPaySession` HTTP requests.
* **Export Helpers**: Added `ExportOrdersJSON`, `ExportOrdersCSV`, and `ExportStatisticsJSON` in `export.go`.
* **Webhook Signature Helper**: Added `ComputeSignature(secret, body)` returning `"sha256=<hex>"`.
* **Batch & Metadata APIs**: Added `SendMessages`, `FetchOrdersBatch`, `FetchCategoryMetadata`, `EditOfferWith`, and `CreateOfferWith` on `GoldenPaySession`.
* **SessionManager Parity**: Wrapped all remaining `GoldenPaySession` and client methods (`CheckConnection`, `ValidateProxy`, `RotateKey`, `FetchOrdersWith`, `CalculateStatistics`, `RefundOrder`, `FetchMarketOffers`, `FetchOfferDetails`, `EditOfferWith`, `CreateOffer`, `CreateOfferWith`, `DeleteOffer`, `DeactivateAllOffers`, `DeleteAllOffers`, `UndercutPrice`, `CalcPrice`, `FetchCategorySubcategories`, `FetchCategoryFilters`, `FetchCategoryMetadata`, `FetchCategoryTree`, `RaiseOffers`, `LeaveReview`, `ReplyToReview`, `FetchProfileReviews`, `UploadChatFile`, `Withdraw`, `FetchChatList`, `FetchSoldOrders`, `EditAllOffers`, `ScalePrices`, `SendMessages`, `FetchOrdersBatch`).
* **GoldenPayBot Extensions**: Added `WithScheduler`, `WithAutoRaise`, `WithWelcomeMessage`, `WithSleepSchedule`, `WithConcurrencyLimit`, `WithAutoDelivery`, `WithAutoReplies` (`AutoReplyRule`), and `WithAutoReview`.

### Changed
* Updated `golang.org/x/net` from `v0.61.0` to `v0.63.0`.

## [2.0.0] - 2026-10-25
### Breaking
* **Context-aware API**: every public method now takes a `context.Context` as
  its first argument (`Connect(ctx)`, `FetchOrders(ctx, ...)`,
  `SendMessage(ctx, ...)`, `WebhookServer.Run(ctx)` with graceful shutdown,
  `DeliveryMessenger.SendDeliveryMessage(ctx, ...)`, etc.).
* A persistent 5xx response after exhausting retries is now an `ErrHTTP`
  error instead of silently returning the error body.
* `WebhookServer.Run` no longer logs to the standard logger; use `WithLogger`.

### Added
* **Automatic retries** with exponential backoff, full jitter and
  `Retry-After` support for transient failures (network errors, HTTP
  429/408/5xx). Configurable via `MaxRetries`, `RetryBaseDelay`,
  `RetryMaxDelay`; per-request timeout via `RequestTimeout`.
* **Structured logging** via `cfg.Logger` (`*log/slog`): retries, session
  reconnects, bot polling errors and webhook handler errors.
* **Metrics**: live request/retry/error counters on the client
  (`client.Metrics().Snapshot()`).
* Tests for parser robustness against malformed HTML, retry behavior and
  metrics counters.
* CI now enforces `gofmt`, runs `go vet` and tests with `-race`; Go version
  is driven by `go.mod`.
* `.gitattributes` pinning LF line endings for Go sources.

* `FetchChatList(ctx)` — all chat conversations from the chat page.
* `UploadChatFile(ctx, filename, data)` — multipart upload for chat
  attachments.
* `FetchSoldOrders(ctx)` — completed sales history (`/orders/sell`).
* Bulk offer operations: `EditAllOffers(ctx, nodeID, patch)` and
  `ScalePrices(ctx, nodeID, factor)`.

### Changed
* Toolchain upgraded to Go 1.27.3; `golang.org/x/net` updated to v0.61.0.
* Repository formatted with gofmt.

## [1.1.0] - 2026-08-03
### Added
* **Advanced Webhooks**: Introduced structured `WebhookEvent` parsing for `NewOrder` and `NewMessage` events instead of raw JSON.
* **Review System**: Added `LeaveReview` endpoint for rating buyers.
* **Order Management**: Added `RefundOrder` and `DeleteOffer` APIs.
* **Examples**: Added `webhook_bot` example to demonstrate new webhook types.
