// Package middleware provides HTTP middleware for the service.
package middleware

import (
	"context"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"

	"github.com/mikelear/leartech-go-common/pkg/auth"
)

// AuthState reports whether the bearer middleware actually initialised.
//
// WHY THIS TYPE EXISTS — and it exists because of an outage in THIS service.
// On 2026-08-13 leartech-billing-api ran fail-closed for hours: every
// authenticated request 401'd because LEARTECH_AUTH_CLIENT_ID was empty and
// go-common's validateConfig refused to build the client. Throughout, the pods
// reported 2/2 Ready and /health 200. No probe, dashboard or rollout showed a
// fault — the service was, from the platform's point of view, perfectly healthy
// and simply refusing everyone.
//
// The refusal was CORRECT. Its invisibility was not. Setting the missing config
// removed the trigger but left the failure MODE intact, so the same silence
// would return the moment any required key went absent again — and the clientId
// literal is an unpinned, Hydra-GENERATED UUID, so that is a live risk rather
// than a hypothetical one.
//
// Exposing the init result lets /health/ready answer honestly, turning a silent
// misconfiguration into a STALLED ROLLOUT: the new ReplicaSet never goes Ready,
// working pods are not retired, and `kubectl rollout status` fails.
//
// Ported from leartech-plan-api, which gained this while adopting the same
// go-common version — the service that taught the lesson should not be the one
// service without it.
//
// A nil *AuthState reports OK, so callers that do not gate readiness are unaffected.
type AuthState struct {
	initErr error
}

// OK reports whether auth is in a serving state. Nil-safe.
//
// THE DISCRIMINATOR, and it is the whole reason this gate is safe to ship.
// "auth did not initialise" covers two situations that must NOT be treated
// alike:
//
//	issuer CONFIGURED, something else missing  → auth was INTENDED to work here
//	                                             and does not. A misconfiguration.
//	                                             Report NOT ready.
//	no issuer configured AT ALL                → this environment has no auth
//	                                             provider. A declared fact, not a
//	                                             fault. Stay ready.
//
// The second case is a JX preview namespace: no Hydra is deployed, so
// SERVER_URL / CLIENT_ID / CLIENT_SECRET are all empty. Holding readiness down
// there makes `helm upgrade --wait` sit until "context deadline exceeded" and
// every preview deploy fails — observed on leartech-billing-api#8 before this
// distinction existed.
//
// The first case is precisely the 2026-08-13 staging outage: SERVER_URL and
// AUDIENCE were set, CLIENT_ID was empty. So the gate still catches the incident
// it was written for, while previews deploy.
//
// Note what does NOT change in a preview: AUTH_ENABLED stays true and every
// authenticated request still 401s. The posture remains fail-CLOSED — this only
// stops an absent provider being reported as a broken one.
// There is no "declares no auth provider" carve-out. An empty issuer used to
// report READY, on the reasoning that it meant this environment had no auth
// provider rather than a broken one. That distinction only existed while
// AUTH_ENABLED did. Nothing can turn auth off now, so an empty issuer is a
// misconfiguration — and the carve-out preserved the precise failure this
// package exists to prevent: 2/2 Ready, /health 200, every request 401.
func (s *AuthState) OK() bool { return s == nil || s.initErr == nil }

// Err returns the initialisation error, or nil. Nil-safe.
func (s *AuthState) Err() error {
	if s == nil {
		return nil
	}
	return s.initErr
}

// BearerAuth returns the /api/v1/subscriptions* bearer middleware.
//
// Three modes, all fail-CLOSED-BY-DEFAULT + nil-safe:
//
//	enabled=false → NO-OP passthrough. Emits an explicit one-line
//	  startup WARNING ("auth: AUTH_ENABLED=false — /api/v1/subscriptions*
//	  is UNAUTHENTICATED (local dev only)") so operators see the "auth
//	  is off" posture in the pod logs; there is NO silent pass-through.
//	  Use only for local dev / kind / test overlays; the chart default
//	  is enabled=true.
//
//	enabled=true + ServiceClient init SUCCEEDS → the go-common
//	  bearer middleware validates the JWT via the configured JWKS AND
//	  enforces the RFC 8707 audience claim. Missing / invalid /
//	  wrong-audience token → 401.
//
//	enabled=true + ServiceClient init FAILS (LEARTECH_AUTH_SERVER_URL
//	  empty, JWKS unreachable, malformed config, …) → returns a
//	  middleware that ALWAYS 401's every /api/v1/subscriptions* request.
//	  This is the fail-CLOSED-BUT-NIL-SAFE stance:
//	    - NOT a panic / log.Fatal — the pod must stay up so /health
//	      continues to answer 200 and previews (or not-yet-ESO-synced
//	      staging) deploy green while /api/v1/subscriptions* stays locked
//	      down.
//	    - NOT a passthrough — an initialisation failure MUST NOT
//	      degrade the guarantee that /api/v1/subscriptions* rejects
//	      unauthenticated requests.
//	  The startup error is logged at ERROR so the mis-wire is loud in
//	  the pod logs and picked up by any log-based alerting.
//
// go-common's current API (v1.1+) is fail-closed-by-default at
// construction: NewServiceClient's validateConfig runs unconditionally
// and returns an error on empty ServerURL / ClientID / ClientSecret /
// Audience — the historical noopClient / cfg.Required=true path this
// wrapper used to defend against is GONE at the library level. We keep
// this wrapper anyway because the THREE-MODE contract above is a
// service-level policy (disabled / OK / init-fail) that go-common
// deliberately does NOT provide — auth.NewServiceClient has no
// disabled-mode and no runtime fail-closed handler; those two shapes
// are what BearerAuth adds on top.
//
// This form discards the init state. Prefer BearerAuthWithState, which returns
// it, so a misconfiguration reaches /health/ready instead of only the logs.
func BearerAuth(cfg auth.VerifierConfig) gin.HandlerFunc {
	mw, _ := BearerAuthWithState(cfg)
	return mw
}

// BearerAuthWithState returns the middleware plus the state a readiness probe
// should consult. See AuthState for why the state is worth surfacing.
func BearerAuthWithState(cfg auth.VerifierConfig) (gin.HandlerFunc, *AuthState) {
	verifier, err := auth.NewVerifier(context.Background(), cfg)
	if err != nil {
		// Fail-CLOSED-BUT-NIL-SAFE: keep the pod alive so /health
		// responds 200 (previews / probes green) but refuse every
		// /api/v1/subscriptions* request with 401 until config is fixed.
		// The error is logged loudly so the mis-wire is visible in
		// operator tooling — do NOT downgrade this to Warn.
		log.Error().Err(err).
			Msg("auth: failed to initialise service client — /api/v1/subscriptions* will 401 until LEARTECH_AUTH_* config is present and JWKS is reachable")
		return failClosed401, &AuthState{initErr: err}
	}
	return auth.Middleware(verifier, nil), &AuthState{}
}

// RequireScope returns a middleware that reads the TokenClaims BearerAuth
// stored in the gin context and 403s if the required scope is missing.
//
// Contract mirrors BearerAuth's three-mode posture — same enabled flag
// threaded through so scope enforcement composes cleanly with auth:
//
//	enabled=false → NO-OP passthrough (matches BearerAuth disabled mode).
//	  No claims are set by the upstream middleware, so a scope check
//	  would 403 every request; that would defeat the local-dev opt-out.
//
//	enabled=true + upstream BearerAuth allowed the request → this
//	  middleware pulls *auth.TokenClaims from the gin context via the
//	  well-known TokenClaimsKey and asserts that at least one of the
//	  required scopes appears on the token. Missing or wrong-typed
//	  claims → 401 (defence-in-depth: upstream should have already
//	  rejected). Wrong scope → 403.
//
// Scopes are checked ANY-OF (matches go-common's Scopes.IsScoped
// semantics). Passing a single scope is the common case; a variadic
// list supports future "either of these two caller types" routes.
//
// The scope decision — both allow AND deny — is logged with the
// route, required scope, seen scopes, and outcome. Per initiative:
// an authz denial that logs nothing is undiagnosable. The token itself
// is NEVER logged.
// RequireScope gates a route on RFC 6749 §3.3 scopes. Unconditional: it used
// to take an `enabled bool` and return a passthrough when false, so the same
// flag that skipped authentication also skipped every scope check.
func RequireScope(required ...string) gin.HandlerFunc {
	requiredScopes := auth.NewScopes(required)
	return func(c *gin.Context) {
		raw, ok := c.Get(auth.TokenClaimsKey)
		if !ok {
			log.Warn().
				Str("route", c.FullPath()).
				Strs("scope_required", required).
				Str("scope_decision", "deny").
				Str("outcome", "401").
				Str("reason", "no_claims_on_context").
				Msg("authz: refusing request — upstream auth did not set claims")
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		claims, ok := raw.(*auth.TokenClaims)
		if !ok || claims == nil {
			log.Warn().
				Str("route", c.FullPath()).
				Strs("scope_required", required).
				Str("scope_decision", "deny").
				Str("outcome", "401").
				Str("reason", "claims_wrong_type").
				Msg("authz: refusing request — TokenClaims not on context")
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		if !claims.Scopes.IsScoped(requiredScopes) {
			// Deny — log with the required scope and the scopes we
			// SAW so operators can tell "wrong caller type" from
			// "unscoped token". Never log the token itself.
			seenScopes := make([]string, 0, len(claims.Scopes))
			for _, s := range claims.Scopes {
				seenScopes = append(seenScopes, string(s))
			}
			log.Warn().
				Str("route", c.FullPath()).
				Strs("scope_required", required).
				Strs("scope_seen", seenScopes).
				Str("tenant", claims.TenantID).
				Str("scope_decision", "deny").
				Str("outcome", "403").
				Msg("authz: scope not permitted")
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		// Allow — log so both sides of the authz decision are
		// diagnosable. Info level; a busy route is expected to
		// emit these routinely.
		log.Info().
			Str("route", c.FullPath()).
			Strs("scope_required", required).
			Str("tenant", claims.TenantID).
			Str("scope_decision", "allow").
			Msg("authz: scope permitted")
		c.Next()
	}
}

// failClosed401 aborts every request with 401. Used when auth is
// enabled but the service-client init failed (e.g. LEARTECH_AUTH_*
// secrets not yet synced by ESO). Keeps the process up so /health
// serves 200 while /api/v1/subscriptions* stays locked down — the
// fail-CLOSED posture without the log.Fatal blast radius.
func failClosed401(c *gin.Context) {
	c.AbortWithStatus(http.StatusUnauthorized)
}
