// Package payments is the PSP seam. billing-api takes payment through a Provider;
// the mock accepts immediately for an authenticated Payment Admin (holding a valid
// token is treated as payment accepted), and a real provider (Stripe/GoCardless)
// drops in behind the same interface without touching orders.
package payments

import "context"

// Charge is the input to a payment attempt.
type Charge struct {
	OrderID      string
	AmountMicros int64
	Currency     string
}

// Result is the outcome of a payment attempt.
type Result struct {
	// Status is one of store.IntentSucceeded / IntentFailed / IntentRequiresPayment.
	Status string
	// ProviderRef is the PSP's own id for the charge; empty for the mock.
	ProviderRef string
	// Provider names the backend ("mock", "stripe").
	Provider string
}

// Provider takes payment for an order.
type Provider interface {
	Charge(ctx context.Context, c Charge) (Result, error)
	Name() string
}
