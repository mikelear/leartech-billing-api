package payments

import (
	"context"
	"testing"
)

// A zero amount (promotion-covered) succeeds without any Stripe call.
//
// proven-by: TestStripe_ZeroAmountSucceedsWithoutCall
func TestStripe_ZeroAmountSucceedsWithoutCall(t *testing.T) {
	s := NewStripe("sk_test_x")
	res, err := s.Charge(context.Background(), Charge{OrderID: "o1", AmountMicros: 0, Currency: "GBP"})
	if err != nil {
		t.Fatalf("zero charge: %v", err)
	}
	if res.Status != StatusSucceeded || res.Provider != "stripe" {
		t.Errorf("got %+v, want succeeded/stripe", res)
	}
	if res.ProviderRef != "" || res.ClientSecret != "" {
		t.Errorf("zero charge should make no intent: %+v", res)
	}
}

// VerifyWebhook refuses when no webhook secret is configured (can't trust the event).
//
// proven-by: TestStripe_VerifyWebhookRequiresSecret
func TestStripe_VerifyWebhookRequiresSecret(t *testing.T) {
	s := NewStripe("sk_test_x")
	if _, _, _, err := s.VerifyWebhook([]byte("{}"), "t=1,v1=abc"); err == nil {
		t.Error("verify without a webhook secret should error")
	}
}
