package payments

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"testing"
	"time"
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

// A correctly-signed event whose API version differs from the SDK's pinned version is
// accepted (not dropped). We construct a valid Stripe signature over a payload that
// declares a different api_version and assert VerifyWebhook resolves it.
//
// proven-by: TestStripe_VerifyWebhookAcceptsVersionMismatch
func TestStripe_VerifyWebhookAcceptsVersionMismatch(t *testing.T) {
	const secret = "whsec_test_secret_123"
	s := NewStripe("sk_test_x").WithWebhookSecret(secret)

	// A payment_intent.succeeded event declaring a future api_version.
	payload := []byte(`{"id":"evt_1","api_version":"2099-01-01.future","type":"payment_intent.succeeded","data":{"object":{"id":"pi_abc"}}}`)
	ts := time.Now().Unix()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(fmt.Sprintf("%d.%s", ts, payload)))
	sig := fmt.Sprintf("t=%d,v1=%s", ts, hex.EncodeToString(mac.Sum(nil)))

	ref, status, ok, err := s.VerifyWebhook(payload, sig)
	if err != nil {
		t.Fatalf("version-mismatch event should be accepted, got err: %v", err)
	}
	if !ok || ref != "pi_abc" || status != StatusSucceeded {
		t.Errorf("got ref=%q status=%q ok=%v, want pi_abc/succeeded/true", ref, status, ok)
	}
}
