package middleware

import (
	"context"
	"net/http"

	"github.com/vance1852/foodlab-assay-control/internal/domain/identity"
	"github.com/vance1852/foodlab-assay-control/internal/reqctx"
	"github.com/vance1852/foodlab-assay-control/internal/security"
)

// SessionResolver is the narrow contract the middleware needs from the identity
// service. Declaring it here keeps the HTTP layer independent of the rest of the
// service surface and makes the guard easy to exercise in isolation.
type SessionResolver interface {
	Authenticate(ctx context.Context, token string) (identity.Principal, error)
}

// ErrorWriter renders an error response in the shared envelope.
type ErrorWriter func(w http.ResponseWriter, r *http.Request, err error)

// Authenticate validates the Authorization header and attaches the principal to
// the request context. Missing, malformed, expired, superseded and revoked tokens
// are all rejected before the handler runs.
func Authenticate(resolver SessionResolver, writeError ErrorWriter) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			token, err := security.BearerToken(r.Header.Get("Authorization"))
			if err != nil {
				writeError(w, r, err)
				return
			}
			principal, err := resolver.Authenticate(r.Context(), token)
			if err != nil {
				writeError(w, r, err)
				return
			}
			next.ServeHTTP(w, r.WithContext(reqctx.WithPrincipal(r.Context(), principal)))
		})
	}
}
