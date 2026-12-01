// Package payments is the PSP seam. billing-api takes payment through a Provider
// chosen by config (see factory.go): "mock" accepts immediately for an authenticated
// Payment Admin (holding a valid token is payment accepted), "stripe" creates a
// Stripe PaymentIntent and confirms asynchronously via a signed webhook. A new
// provider drops in behind this interface without touching orders.
package payments

import "context"

// Charge is the input to a payment attempt.
type Charge struct {
	OrderID      string
	AmountMicros int64
	Currency     string
}

// Payment status values, mirroring store.Intent* so the handler maps them directly.
const (
	StatusSucceeded       = "succeeded"
	StatusFailed          = "failed"
	StatusRequiresPayment = "requires_payment"
)

// Result is the outcome of a Charge. A synchronous provider (mock) returns
// StatusSucceeded immediately. An asynchronous provider (stripe) returns
// StatusRequiresPayment with a ClientSecret the SPA uses to confirm; the real
// outcome arrives later on the webhook, keyed by ProviderRef.
type Result struct {
	// Status is one of StatusSucceeded / StatusFailed / StatusRequiresPayment.
	Status string
	// ProviderRef is the PSP's own id for the charge (the PaymentIntent id for
	// stripe); empty for the mock. The webhook correlates on this.
	ProviderRef string
	// ClientSecret is handed to the browser SDK to confirm an async payment
	// (Stripe's PaymentIntent client_secret). Empty for synchronous providers.
	ClientSecret string
	// Provider names the backend ("mock", "stripe").
	Provider string
}

// Provider takes payment for an order.
type Provider interface {
	Charge(ctx context.Context, c Charge) (Result, error)
	Name() string
}

// WebhookVerifier is implemented by providers that confirm payments asynchronously.
// The handler calls Verify with the raw request body + signature header; it returns
// the correlation ref (ProviderRef) and the resolved status. A provider without
// webhooks (mock) does not implement this.
type WebhookVerifier interface {
	// VerifyWebhook validates the signature and returns the PaymentIntent ref and
	// its resolved status (StatusSucceeded / StatusFailed), or ok=false to ignore an
	// event type we do not act on.
	VerifyWebhook(payload []byte, signatureHeader string) (ref string, status string, ok bool, err error)
}
