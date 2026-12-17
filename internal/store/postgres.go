package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore is the Postgres-backed Store.
type PostgresStore struct {
	pool *pgxpool.Pool
}

// NewPostgresStore opens a pool against the DSN.
func NewPostgresStore(ctx context.Context, dsn string) (*PostgresStore, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("parse dsn: %w", err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open pool: %w", err)
	}
	return &PostgresStore{pool: pool}, nil
}

// Close releases the pool.
func (s *PostgresStore) Close() { s.pool.Close() }

const orderCols = `id,tenant_id,created_by,plan_code,cluster_name,region,status,amount_micros,currency,promo_code,features,created_at,updated_at`

func scanOrder(row pgx.Row) (*Order, error) {
	var o Order
	var features []byte
	err := row.Scan(&o.ID, &o.TenantID, &o.CreatedBy, &o.PlanCode, &o.ClusterName, &o.Region,
		&o.Status, &o.AmountMicros, &o.Currency, &o.PromoCode, &features, &o.CreatedAt, &o.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err == nil && len(features) > 0 {
		_ = json.Unmarshal(features, &o.Features) // the column is JSONB; [] on a failed decode is honest
	}
	return &o, err
}

// ListOrders implements Store.
func (s *PostgresStore) ListOrders(ctx context.Context, tenantID string) ([]Order, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+orderCols+` FROM orders WHERE tenant_id=$1 ORDER BY created_at DESC`, tenantID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Order, 0)
	for rows.Next() {
		o, err := scanOrder(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *o)
	}
	return out, rows.Err()
}

// GetOrder implements Store.
func (s *PostgresStore) GetOrder(ctx context.Context, id string) (*Order, error) {
	return scanOrder(s.pool.QueryRow(ctx, `SELECT `+orderCols+` FROM orders WHERE id=$1`, id))
}

// GetOrderByCluster implements Store.
func (s *PostgresStore) GetOrderByCluster(ctx context.Context, tenantID, clusterName string) (*Order, error) {
	return scanOrder(s.pool.QueryRow(ctx, `SELECT `+orderCols+` FROM orders WHERE tenant_id=$1 AND cluster_name=$2`, tenantID, clusterName))
}

// CreateOrder implements Store.
func (s *PostgresStore) CreateOrder(ctx context.Context, o *Order) error {
	features := o.Features
	if features == nil {
		features = []string{}
	}
	raw, err := json.Marshal(features)
	if err != nil {
		return err
	}
	return s.pool.QueryRow(ctx,
		`INSERT INTO orders (tenant_id,created_by,plan_code,cluster_name,region,status,amount_micros,currency,promo_code,features)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id,created_at,updated_at`,
		o.TenantID, o.CreatedBy, o.PlanCode, o.ClusterName, o.Region, o.Status, o.AmountMicros, o.Currency, o.PromoCode, raw,
	).Scan(&o.ID, &o.CreatedAt, &o.UpdatedAt)
}

// SetOrderStatus implements Store.
func (s *PostgresStore) SetOrderStatus(ctx context.Context, id, status string) error {
	_, err := s.pool.Exec(ctx, `UPDATE orders SET status=$2, updated_at=now() WHERE id=$1`, id, status)
	return err
}

const intentCols = `id,order_id,provider,provider_ref,status,amount_micros,currency,created_at`

func scanIntent(row pgx.Row) (*PaymentIntent, error) {
	var p PaymentIntent
	err := row.Scan(&p.ID, &p.OrderID, &p.Provider, &p.ProviderRef, &p.Status, &p.AmountMicros, &p.Currency, &p.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &p, err
}

// CreateIntent implements Store.
func (s *PostgresStore) CreateIntent(ctx context.Context, p *PaymentIntent) error {
	return s.pool.QueryRow(ctx,
		`INSERT INTO payment_intents (order_id,provider,provider_ref,status,amount_micros,currency)
		 VALUES ($1,$2,$3,$4,$5,$6) RETURNING id,created_at`,
		p.OrderID, p.Provider, p.ProviderRef, p.Status, p.AmountMicros, p.Currency,
	).Scan(&p.ID, &p.CreatedAt)
}

// GetIntent implements Store.
func (s *PostgresStore) GetIntent(ctx context.Context, id string) (*PaymentIntent, error) {
	return scanIntent(s.pool.QueryRow(ctx, `SELECT `+intentCols+` FROM payment_intents WHERE id=$1`, id))
}

// GetIntentByOrder implements Store.
func (s *PostgresStore) GetIntentByOrder(ctx context.Context, orderID string) (*PaymentIntent, error) {
	return scanIntent(s.pool.QueryRow(ctx, `SELECT `+intentCols+` FROM payment_intents WHERE order_id=$1 ORDER BY created_at DESC LIMIT 1`, orderID))
}

// GetIntentByProviderRef implements Store.
func (s *PostgresStore) GetIntentByProviderRef(ctx context.Context, providerRef string) (*PaymentIntent, error) {
	row := s.pool.QueryRow(ctx, `SELECT `+intentCols+` FROM payment_intents WHERE provider_ref=$1`, providerRef)
	p, err := scanIntent(row)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	return p, err
}

// SetIntentStatus implements Store.
func (s *PostgresStore) SetIntentStatus(ctx context.Context, id, status, providerRef string) error {
	_, err := s.pool.Exec(ctx, `UPDATE payment_intents SET status=$2, provider_ref=COALESCE(NULLIF($3,''),provider_ref) WHERE id=$1`, id, status, providerRef)
	return err
}
