package payments

import (
	"context"
	"fmt"

	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/paymentintent"
	"github.com/stripe/stripe-go/v81/webhook"
)

// Stripe is the Stripe PSP adapter. Charge creates a PaymentIntent (test or live,
// decided by the secret key) and returns StatusRequiresPayment + a client_secret the
// browser confirms; the real outcome arrives on the webhook. A promotion-covered
// £0 order needs no Stripe call and succeeds synchronously.
type Stripe struct {
	secretKey     string
	webhookSecret string
}

// NewStripe builds the adapter with a secret key. The webhook secret is set
// separately (it's known only after the webhook endpoint is registered).
func NewStripe(secretKey string) *Stripe {
	return &Stripe{secretKey: secretKey}
}

// WithWebhookSecret returns a new Stripe configured to verify webhook signatures,
// leaving the receiver unchanged (no shared-pointer mutation).
func (s *Stripe) WithWebhookSecret(whSecret string) *Stripe {
	cp := *s
	cp.webhookSecret = whSecret
	return &cp
}

// Name implements Provider.
func (s *Stripe) Name() string { return "stripe" }

// Charge implements Provider. A zero amount (promotion-covered) succeeds without a
// Stripe call. Otherwise it creates a PaymentIntent and returns the client_secret
// for the SPA to confirm; the webhook resolves the final status.
//
// proven-by: TestStripe_ZeroAmountSucceedsWithoutCall
func (s *Stripe) Charge(ctx context.Context, c Charge) (Result, error) {
	if c.AmountMicros <= 0 {
		// Promotion-covered / free: nothing to charge.
		return Result{Status: StatusSucceeded, Provider: "stripe"}, nil
	}

	// Stripe amounts are in the smallest currency unit (pence for GBP). Our ledger is
	// micros (1e6 per unit); 1e4 micros == 1 penny.
	amountMinor := c.AmountMicros / 10_000

	stripe.Key = s.secretKey
	pi, err := paymentintent.New(&stripe.PaymentIntentParams{
		Amount:   stripe.Int64(amountMinor),
		Currency: stripe.String(stringLowerCurrency(c.Currency)),
		Metadata: map[string]string{"order_id": c.OrderID},
		AutomaticPaymentMethods: &stripe.PaymentIntentAutomaticPaymentMethodsParams{
			Enabled: stripe.Bool(true),
		},
	})
	if err != nil {
		return Result{Status: StatusFailed, Provider: "stripe"}, fmt.Errorf("stripe create intent: %w", err)
	}
	return Result{
		Status:       StatusRequiresPayment,
		ProviderRef:  pi.ID,
		ClientSecret: pi.ClientSecret,
		Provider:     "stripe",
	}, nil
}

// VerifyWebhook implements WebhookVerifier: validates the Stripe signature and maps
// payment_intent.succeeded/payment_failed to a resolved status keyed by the intent
// id. Other event types return ok=false (ignored).
//
// proven-by: TestStripe_VerifyWebhookRequiresSecret
func (s *Stripe) VerifyWebhook(payload []byte, signatureHeader string) (ref string, status string, ok bool, err error) {
	if s.webhookSecret == "" {
		return "", "", false, fmt.Errorf("stripe webhook secret not configured")
	}
	// IgnoreAPIVersionMismatch: the Stripe account's webhook API version may differ
	// from the SDK's pinned version. We read only the event TYPE and the PaymentIntent
	// id, both stable across versions, so the mismatch is accepted rather than dropping
	// a correctly-signed event.
	// proven-by: TestStripe_VerifyWebhookAcceptsVersionMismatch
	event, err := webhook.ConstructEventWithOptions(payload, signatureHeader, s.webhookSecret,
		webhook.ConstructEventOptions{IgnoreAPIVersionMismatch: true})
	if err != nil {
		return "", "", false, fmt.Errorf("stripe webhook signature: %w", err)
	}
	switch event.Type {
	case "payment_intent.succeeded":
		return intentID(event), StatusSucceeded, true, nil
	case "payment_intent.payment_failed", "payment_intent.canceled":
		return intentID(event), StatusFailed, true, nil
	default:
		return "", "", false, nil
	}
}

// intentID pulls the PaymentIntent id out of the event's data object.
func intentID(e stripe.Event) string {
	if e.Data == nil {
		return ""
	}
	if id, ok := e.Data.Object["id"].(string); ok {
		return id
	}
	return ""
}

func stringLowerCurrency(c string) string {
	if c == "" {
		return "gbp"
	}
	out := make([]rune, 0, len(c))
	for _, r := range c {
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		out = append(out, r)
	}
	return string(out)
}
