package store

import "context"

// Store is the persistence contract used by the handlers. Postgres is the sole
// backend; a fake lives in fake.go for unit tests.
type Store interface {
	// Orders — one per cluster; many per tenant.
	ListOrders(ctx context.Context, tenantID string) ([]Order, error)
	GetOrder(ctx context.Context, id string) (*Order, error)
	GetOrderByCluster(ctx context.Context, tenantID, clusterName string) (*Order, error)
	CreateOrder(ctx context.Context, o *Order) error
	SetOrderStatus(ctx context.Context, id, status string) error

	// Payment intents — the PSP-shaped record of taking payment for an order.
	CreateIntent(ctx context.Context, p *PaymentIntent) error
	GetIntent(ctx context.Context, id string) (*PaymentIntent, error)
	GetIntentByOrder(ctx context.Context, orderID string) (*PaymentIntent, error)
	// GetIntentByProviderRef finds the intent by the PSP's charge id (the webhook key).
	GetIntentByProviderRef(ctx context.Context, providerRef string) (*PaymentIntent, error)
	SetIntentStatus(ctx context.Context, id, status, providerRef string) error
}
