package payments

import (
	"fmt"
	"strings"
)

// Config selects and configures the payment Provider.
type Config struct {
	// Provider is "mock" (default) or "stripe".
	Provider string
	// StripeSecretKey is the Stripe secret key (test or live). Required for stripe.
	StripeSecretKey string
}

// New builds the Provider named by cfg.Provider. "mock" (or empty) returns the
// preview provider that accepts any authenticated charge. "stripe" returns the
// Stripe adapter; it requires a secret key.
//
// proven-by: TestNew_SelectsProvider
func New(cfg Config) (Provider, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Provider)) {
	case "", "mock":
		return NewMock(), nil
	case "stripe":
		if strings.TrimSpace(cfg.StripeSecretKey) == "" {
			return nil, fmt.Errorf("payments: provider=stripe requires LEARTECH_STRIPE_SECRET_KEY")
		}
		return NewStripe(cfg.StripeSecretKey), nil
	default:
		return nil, fmt.Errorf("payments: unknown provider %q (want mock|stripe)", cfg.Provider)
	}
}
