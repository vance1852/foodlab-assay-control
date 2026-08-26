// Package reqctx carries request scoped values. Keeping the keys private makes
// the context contract explicit: only this package can attach a principal or a
// request identifier, and every other layer reads them through accessors.
package reqctx

import (
	"context"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/identity"
)

type contextKey int

const (
	keyRequestID contextKey = iota + 1
	keyPrincipal
	keyOperation
)

// WithRequestID attaches the correlation identifier.
func WithRequestID(ctx context.Context, requestID string) context.Context {
	return context.WithValue(ctx, keyRequestID, requestID)
}

// RequestID returns the correlation identifier or an empty string.
func RequestID(ctx context.Context) string {
	value, _ := ctx.Value(keyRequestID).(string)
	return value
}

// WithPrincipal attaches the authenticated caller.
func WithPrincipal(ctx context.Context, principal identity.Principal) context.Context {
	return context.WithValue(ctx, keyPrincipal, principal)
}

// Principal returns the authenticated caller. Handlers that are mounted behind
// the authentication middleware treat a missing principal as an internal error
// rather than as an anonymous request, because that combination means the route
// was wired without its guard.
func Principal(ctx context.Context) (identity.Principal, error) {
	principal, ok := ctx.Value(keyPrincipal).(identity.Principal)
	if !ok {
		return identity.Principal{}, apperr.New(apperr.CodeUnauthenticated, "authentication is required")
	}
	return principal, nil
}

// WithOperation labels the current operation for logs and audit fallbacks.
func WithOperation(ctx context.Context, operation string) context.Context {
	return context.WithValue(ctx, keyOperation, operation)
}

// Operation returns the current operation label.
func Operation(ctx context.Context) string {
	value, _ := ctx.Value(keyOperation).(string)
	return value
}
