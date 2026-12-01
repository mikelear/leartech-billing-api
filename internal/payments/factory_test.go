package payments

import "testing"

// New selects the provider named by config; stripe without a key is an error.
//
// proven-by: TestNew_SelectsProvider
func TestNew_SelectsProvider(t *testing.T) {
	if p, err := New(Config{Provider: ""}); err != nil || p.Name() != "mock" {
		t.Errorf("empty => mock: %v %v", p, err)
	}
	if p, err := New(Config{Provider: "mock"}); err != nil || p.Name() != "mock" {
		t.Errorf("mock: %v %v", p, err)
	}
	if p, err := New(Config{Provider: "stripe", StripeSecretKey: "sk_test_x"}); err != nil || p.Name() != "stripe" {
		t.Errorf("stripe: %v %v", p, err)
	}
	if _, err := New(Config{Provider: "stripe"}); err == nil {
		t.Error("stripe without a key should error")
	}
	if _, err := New(Config{Provider: "bogus"}); err == nil {
		t.Error("unknown provider should error")
	}
}
