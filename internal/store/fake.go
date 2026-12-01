package store

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"
)

// Fake is an in-memory Store for unit tests. Not concurrency-safe.
type Fake struct {
	Orders  map[string]*Order
	Intents map[string]*PaymentIntent
}

// NewFake builds an empty Fake.
func NewFake() *Fake {
	return &Fake{Orders: map[string]*Order{}, Intents: map[string]*PaymentIntent{}}
}

// ListOrders implements store.Store.
func (f *Fake) ListOrders(_ context.Context, tenantID string) ([]Order, error) {
	out := make([]Order, 0, len(f.Orders))
	for _, o := range f.Orders {
		if o.TenantID == tenantID {
			out = append(out, *o)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// GetOrder implements store.Store.
func (f *Fake) GetOrder(_ context.Context, id string) (*Order, error) {
	if o, ok := f.Orders[id]; ok {
		c := *o
		return &c, nil
	}
	return nil, nil
}

// GetOrderByCluster implements store.Store.
func (f *Fake) GetOrderByCluster(_ context.Context, tenantID, clusterName string) (*Order, error) {
	for _, o := range f.Orders {
		if o.TenantID == tenantID && o.ClusterName == clusterName {
			c := *o
			return &c, nil
		}
	}
	return nil, nil
}

// CreateOrder implements store.Store.
func (f *Fake) CreateOrder(_ context.Context, o *Order) error {
	if o.ID == "" {
		o.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	o.CreatedAt, o.UpdatedAt = now, now
	c := *o
	f.Orders[o.ID] = &c
	return nil
}

// SetOrderStatus implements store.Store.
func (f *Fake) SetOrderStatus(_ context.Context, id, status string) error {
	if o, ok := f.Orders[id]; ok {
		o.Status = status
		o.UpdatedAt = time.Now().UTC()
	}
	return nil
}

// CreateIntent implements store.Store.
func (f *Fake) CreateIntent(_ context.Context, p *PaymentIntent) error {
	if p.ID == "" {
		p.ID = uuid.NewString()
	}
	p.CreatedAt = time.Now().UTC()
	c := *p
	f.Intents[p.ID] = &c
	return nil
}

// GetIntent implements store.Store.
func (f *Fake) GetIntent(_ context.Context, id string) (*PaymentIntent, error) {
	if p, ok := f.Intents[id]; ok {
		c := *p
		return &c, nil
	}
	return nil, nil
}

// GetIntentByOrder implements store.Store.
func (f *Fake) GetIntentByOrder(_ context.Context, orderID string) (*PaymentIntent, error) {
	for _, p := range f.Intents {
		if p.OrderID == orderID {
			c := *p
			return &c, nil
		}
	}
	return nil, nil
}

// GetIntentByProviderRef implements store.Store.
func (f *Fake) GetIntentByProviderRef(_ context.Context, providerRef string) (*PaymentIntent, error) {
	for _, p := range f.Intents {
		if p.ProviderRef == providerRef && providerRef != "" {
			cp := *p
			return &cp, nil
		}
	}
	return nil, nil
}

// SetIntentStatus implements store.Store.
func (f *Fake) SetIntentStatus(_ context.Context, id, status, providerRef string) error {
	if p, ok := f.Intents[id]; ok {
		p.Status = status
		if providerRef != "" {
			p.ProviderRef = providerRef
		}
	}
	return nil
}
