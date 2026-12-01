package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/rs/zerolog/log"

	"github.com/mikelear/leartech-go-common/pkg/auth"
)

// MultiAudience validates an inbound token against the PRIMARY verifier first and,
// failing that, against each EXTRA verifier (the public MCP-host audience), then
// enforces an ANY-OF scope check — so a token valid under any configured audience is
// accepted and the scope is the authority. This is the users/notifications pattern:
// the subscriptions MCP forwards the caller's token audienced to the MCP HOST, and
// OSS Hydra has no RFC 8693 to re-audience it, so the service additively accepts
// the host audience. Widening which audience is admitted is not widening who is.
//
// proven-by: TestMultiAudience_AcceptsPrimaryAndExtra
func MultiAudience(primary *auth.Verifier, extras []*auth.Verifier, required ...string) gin.HandlerFunc {
	verifiers := make([]*auth.Verifier, 0, 1+len(extras))
	verifiers = append(verifiers, primary)
	verifiers = append(verifiers, extras...)
	requiredScopes := auth.NewScopes(required)

	return func(gc *gin.Context) {
		token, err := bearerFromGin(gc)
		if err != nil {
			gc.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		var claims *auth.TokenClaims
		for _, v := range verifiers {
			if v == nil {
				continue
			}
			if tc, decErr := v.DecodeToken(token); decErr == nil {
				claims = tc
				break
			}
		}
		if claims == nil {
			log.Debug().Msg("multi-audience: token rejected by every configured verifier")
			gc.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		if len(requiredScopes) > 0 && !claims.Scopes.IsScoped(requiredScopes) {
			seen := make([]string, 0, len(claims.Scopes))
			for _, sc := range claims.Scopes {
				seen = append(seen, string(sc))
			}
			log.Warn().Strs("scope_required", required).Strs("scope_seen", seen).Str("tenant", claims.TenantID).
				Str("scope_decision", "deny").Msg("multi-audience: scope not permitted")
			gc.AbortWithStatus(http.StatusForbidden)
			return
		}
		gc.Set(auth.TokenClaimsKey, claims)
		gc.Next()
	}
}

// bearerFromGin extracts the Bearer token from the Authorization header.
func bearerFromGin(gc *gin.Context) (string, error) {
	h := gc.GetHeader("Authorization")
	const p = "Bearer "
	if len(h) <= len(p) || !strings.EqualFold(h[:len(p)], p) {
		return "", http.ErrNoCookie
	}
	return strings.TrimSpace(h[len(p):]), nil
}
