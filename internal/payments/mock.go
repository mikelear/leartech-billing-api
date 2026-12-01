package payments

import "context"

// Mock is the preview-era provider: an authenticated Payment Admin reaching this
// point has a valid token, which we treat as payment accepted. It succeeds
// with no ProviderRef. A zero amount (promotion-covered) succeeds the same way.
//
// This is the whole "we have a token = payment accepted" rule, in one place, behind
// the Provider interface — so turning on a real PSP is a new implementation, not an
// edit to orders.
//
// proven-by: TestMock_AlwaysSucceeds
type Mock struct{}

// NewMock returns the preview provider.
func NewMock() *Mock { return &Mock{} }

// Charge implements Provider — succeeds for any authenticated charge.
//
// proven-by: TestMock_AlwaysSucceeds
func (m *Mock) Charge(_ context.Context, _ Charge) (Result, error) {
	return Result{Status: StatusSucceeded, Provider: "mock"}, nil
}

// Name implements Provider.
func (m *Mock) Name() string { return "mock" }
