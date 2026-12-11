# billing-api end2end — the integration flows

`run.sh` (the pipeline-catalog end2end task's contract) runs in two modes:

- **preview** (CI PR): the preview deploys billing-api alone — Noop
  subscription client, mock PSP — so the subset asserts health and that the
  API surface is auth-gated. The cross-service flows cannot run here.
- **staging** (`STAGING_URL` from the staging dispatch, or `E2E_BASE` for a
  local run against the deployed stack): the full chain —
  the promo happy path (campaign → order £0 → paid → clusterless subscription
  minted → bind names the cluster) and the failure paths:
  unknown promo → 409 `reason=unknown`; reuse → 409
  `reason=already_redeemed`; bind with no subscription → 404; a second bind
  on the same cluster → 409.

Local run against staging:

    E2E_BASE=https://billing-api-ship-proven.jx.leartech.com \
    TOKEN=<a user token with billing:write> \
    E2E_TENANT=<your tenant id> \
    bash end2end/run.sh
