// Package store is the Postgres persistence for billing: orders and payment
// intents. An ORDER provisions one CLUSTER (1:1 with a subscription in
// subscription-api); a tenant has many. A PAYMENT INTENT is the PSP-shaped record
// of taking payment for an order — mock today (an authenticated Payment Admin
// succeeds immediately), a real provider later behind the same interface.
package store

import "time"

// Order is one cluster purchase. One order == one cluster == one subscription.
type Order struct {
	ID           string `json:"id"`
	TenantID     string `json:"tenantId"`
	CreatedBy    string `json:"createdBy"`
	PlanCode     string `json:"planCode"`
	ClusterName  string `json:"clusterName"`
	Region       string `json:"region"`
	Status       string `json:"status"`
	AmountMicros int64  `json:"amountMicros"`
	Currency     string `json:"currency"`
	PromoCode    string `json:"promoCode,omitempty"`
	// Features are the add-on codes bought with this cluster (the catalogue lives in
	// subscription-api). They are granted to the subscription when the order is PAID.
	Features  []string  `json:"features,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// Order status values.
const (
	OrderDraft           = "draft"
	OrderAwaitingPayment = "awaiting_payment"
	OrderPaid            = "paid"
	OrderProvisioning    = "provisioning"
	OrderActive          = "active"
	OrderFailed          = "failed"
	OrderCancelled       = "cancelled"
)

// PaymentIntent is the PSP-shaped record of taking payment for an order.
type PaymentIntent struct {
	ID           string    `json:"id"`
	OrderID      string    `json:"orderId"`
	Provider     string    `json:"provider"`
	ProviderRef  string    `json:"providerRef"`
	Status       string    `json:"status"`
	AmountMicros int64     `json:"amountMicros"`
	Currency     string    `json:"currency"`
	CreatedAt    time.Time `json:"createdAt"`
}

// Payment intent status values.
const (
	IntentRequiresPayment = "requires_payment"
	IntentSucceeded       = "succeeded"
	IntentFailed          = "failed"
)
