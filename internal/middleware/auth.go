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
type AuthState struct {
	initErr error
}

// OK reports whether auth is in a serving state. Nil-safe.
func (s *AuthState) OK() bool { return s == nil || s.initErr == nil }

// Err returns the initialisation error, or nil. Nil-safe.
func (s *AuthState) Err() error {
	if s == nil {
		return nil
	}
	return s.initErr
}

// BearerAuth returns the /api/v1/subscriptions* bearer middleware.
func BearerAuth(cfg auth.VerifierConfig) gin.HandlerFunc {
	mw, _ := BearerAuthWithState(cfg)
	return mw
}

// BearerAuthWithState returns the middleware plus the state a readiness probe
func BearerAuthWithState(cfg auth.VerifierConfig) (gin.HandlerFunc, *AuthState) {
	verifier, err := auth.NewVerifier(context.Background(), cfg)
	if err != nil {
		// Fail-CLOSED-BUT-NIL-SAFE: keep the pod alive so /health
		log.Error().Err(err).
			Msg("auth: failed to initialise service client — /api/v1/subscriptions* will 401 until LEARTECH_AUTH_* config is present and JWKS is reachable")
		return failClosed401, &AuthState{initErr: err}
	}
	return auth.Middleware(verifier, nil), &AuthState{}
}

// RequireScope returns a middleware that reads the TokenClaims BearerAuth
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
func failClosed401(c *gin.Context) {
	c.AbortWithStatus(http.StatusUnauthorized)
}
