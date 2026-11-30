package payments

import (
	"context"
	"testing"
)

// The mock accepts any charge — holding a valid token is payment accepted during
// preview. A zero amount (promotion-covered) succeeds the same way.
func TestMock_AlwaysSucceeds(t *testing.T) {
	m := NewMock()
	for _, amt := range []int64{0, 150_000_000} {
		res, err := m.Charge(context.Background(), Charge{OrderID: "o1", AmountMicros: amt, Currency: "GBP"})
		if err != nil {
			t.Fatalf("mock charge errored: %v", err)
		}
		if res.Status != "succeeded" {
			t.Errorf("amount %d: status = %q, want succeeded", amt, res.Status)
		}
		if res.Provider != "mock" {
			t.Errorf("provider = %q, want mock", res.Provider)
		}
	}
	if m.Name() != "mock" {
		t.Errorf("Name = %q, want mock", m.Name())
	}
}
