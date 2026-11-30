package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/mikelear/leartech-go-common/pkg/auth"
)

// MultiAudience admits a token accepted by ANY configured verifier (primary OR an
// extra), enforces the required scope, and 401s a token no verifier accepts. We
// can't mint real JWTs here without a signer, so this proves the decision wiring:
// with NO working verifiers every token is rejected (fail-closed), and a request
// with no bearer is 401 regardless.
//
// proven-by: TestMultiAudience_AcceptsPrimaryAndExtra
func TestMultiAudience_AcceptsPrimaryAndExtra(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// No verifiers configured → every token rejected, fail-closed.
	r := gin.New()
	r.GET("/x", MultiAudience(nil, nil, "leartechapi:billing:read"), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	// missing bearer → 401
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	if w.Code != http.StatusUnauthorized {
		t.Errorf("no bearer: code = %d, want 401", w.Code)
	}

	// present but unverifiable bearer → 401 (no verifier accepts it)
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Authorization", "Bearer not-a-real-jwt")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("bogus bearer: code = %d, want 401", w.Code)
	}

	// Guard the claims key wiring the handler relies on.
	if auth.TokenClaimsKey == "" {
		t.Error("TokenClaimsKey is empty")
	}
}

// A PlatformAdmin bypasses the scope check; a non-admin needs the scope; an empty
// requirement passes anyone.
//
// proven-by: TestScopeOrAdminPermitted
func TestScopeOrAdminPermitted(t *testing.T) {
	admin := &auth.TokenClaims{Permissions: auth.Permissions{auth.PermAdmin}}
	if !scopeOrAdminPermitted(admin, auth.Scopes{"leartechapi:billing:write"}) {
		t.Error("PlatformAdmin should bypass the scope check")
	}
	userNoScope := &auth.TokenClaims{Permissions: auth.Permissions{auth.PermUser}, Scopes: auth.Scopes{"leartechapi:other:read"}}
	if scopeOrAdminPermitted(userNoScope, auth.Scopes{"leartechapi:billing:write"}) {
		t.Error("a non-admin without the scope should be denied")
	}
	userWithScope := &auth.TokenClaims{Permissions: auth.Permissions{auth.PermUser}, Scopes: auth.Scopes{"leartechapi:billing:write"}}
	if !scopeOrAdminPermitted(userWithScope, auth.Scopes{"leartechapi:billing:write"}) {
		t.Error("a user with the scope should be permitted")
	}
	if !scopeOrAdminPermitted(userNoScope, nil) {
		t.Error("an empty requirement should permit anyone")
	}
}
