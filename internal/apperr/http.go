package apperr

import (
	"context"
	"errors"
	"net/http"
)

// HTTPStatus maps a stable code to the HTTP status served to clients. Unknown
// codes are reported as 500 so a new code can never silently become a 200.
func HTTPStatus(code Code) int {
	switch code {
	case CodeInvalidArgument:
		return http.StatusBadRequest
	case CodeUnauthenticated:
		return http.StatusUnauthorized
	case CodePermissionDenied:
		return http.StatusForbidden
	case CodeNotFound:
		return http.StatusNotFound
	case CodeConflict:
		return http.StatusConflict
	case CodeFailedPrecondition:
		return http.StatusUnprocessableEntity
	case CodeExhausted:
		return http.StatusTooManyRequests
	case CodeCanceled:
		return 499
	case CodeDeadlineExceeded:
		return http.StatusGatewayTimeout
	case CodeUnavailable:
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

// FromContextError translates a context failure into the matching application
// error. Cancellation and deadlines must stay distinguishable all the way to the
// transport layer, otherwise a client abort would be reported as a server bug.
func FromContextError(err error) *Error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, context.Canceled):
		return Wrap(CodeCanceled, "request canceled by caller", err)
	case errors.Is(err, context.DeadlineExceeded):
		return Wrap(CodeDeadlineExceeded, "request deadline exceeded", err)
	default:
		return nil
	}
}

// Classify normalises any error into an *Error, preserving the cause chain.
// Context failures keep their dedicated codes; already classified errors are
// returned untouched.
func Classify(err error) *Error {
	if err == nil {
		return nil
	}
	var typed *Error
	if errors.As(err, &typed) {
		return typed
	}
	if converted := FromContextError(err); converted != nil {
		return converted
	}
	return Wrap(CodeInternal, "unexpected internal error", err)
}
