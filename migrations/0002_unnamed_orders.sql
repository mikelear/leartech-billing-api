-- +goose Up
-- ONE ORDER PER *NAMED* CLUSTER, and no restriction on unnamed purchases.
--
-- A new purchase leaves cluster_name blank: the cluster is named during setup, and
-- the order is what pays for it. UNIQUE (tenant_id, cluster_name) counted '' as a
-- value, so the FIRST unnamed order took the slot for every later one and the next
-- "continue to payment" failed with `create order` (500) — measured live on the
-- build cluster 2026-12-04, order 5e36a8bd (blank, awaiting_payment) blocking every
-- subsequent purchase for that tenant.
--
-- The handler already intends this: "a blank name (a new purchase, named later at
-- setup) skips the uniqueness guard". It skipped the application check and not the
-- constraint. This makes the database agree with the handler.
--
-- proven-by: TestTwoUnnamedOrdersCoexist
-- proven-by: TestASecondOrderForANamedClusterIsRefused

ALTER TABLE orders DROP CONSTRAINT orders_tenant_id_cluster_name_key;

CREATE UNIQUE INDEX orders_one_per_named_cluster
    ON orders (tenant_id, cluster_name)
    WHERE cluster_name <> '';

-- +goose Down
DROP INDEX orders_one_per_named_cluster;
ALTER TABLE orders ADD CONSTRAINT orders_tenant_id_cluster_name_key UNIQUE (tenant_id, cluster_name);
