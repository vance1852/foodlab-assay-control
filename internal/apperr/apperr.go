// Package apperr defines the stable error vocabulary shared by the domain,
// service, repository and transport layers of the assay control platform.
//
// Every failure that crosses a package boundary is wrapped into *Error so the
// HTTP layer can map it to a stable machine readable code without inspecting
// concrete driver or domain types. Wrapping always preserves the original cause
// so callers can keep using errors.Is and errors.As.
package apperr

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Code is the stable, client visible error classification.
type Code string

const (
	// CodeInvalidArgument marks malformed or semantically invalid input.
	CodeInvalidArgument Code = "invalid_argument"
	// CodeUnauthenticated marks a missing, expired or revoked session.
	CodeUnauthenticated Code = "unauthenticated"
	// CodePermissionDenied marks an authenticated actor without the role
	// required by the requested operation.
	CodePermissionDenied Code = "permission_denied"
	// CodeNotFound marks a missing entity.
	CodeNotFound Code = "not_found"
	// CodeConflict marks a lost update, duplicate key or version mismatch.
	CodeConflict Code = "conflict"
	// CodeFailedPrecondition marks a request that is well formed but not
	// allowed by the current business state.
	CodeFailedPrecondition Code = "failed_precondition"
	// CodeExhausted marks a depleted business capacity such as retention slots.
	CodeExhausted Code = "resource_exhausted"
	// CodeCanceled marks a context cancellation observed while serving.
	CodeCanceled Code = "canceled"
	// CodeDeadlineExceeded marks a context deadline observed while serving.
	CodeDeadlineExceeded Code = "deadline_exceeded"
	// CodeUnavailable marks a dependency that is temporarily unusable.
	CodeUnavailable Code = "unavailable"
	// CodeInternal marks an unexpected failure.
	CodeInternal Code = "internal"
)

// Sentinel errors let callers match on a classification with errors.Is while
// keeping the concrete message and cause of the original failure.
var (
	ErrInvalidArgument    = &Error{code: CodeInvalidArgument, message: "invalid argument"}
	ErrUnauthenticated    = &Error{code: CodeUnauthenticated, message: "unauthenticated"}
	ErrPermissionDenied   = &Error{code: CodePermissionDenied, message: "permission denied"}
	ErrNotFound           = &Error{code: CodeNotFound, message: "not found"}
	ErrConflict           = &Error{code: CodeConflict, message: "conflict"}
	ErrFailedPrecondition = &Error{code: CodeFailedPrecondition, message: "failed precondition"}
	ErrExhausted          = &Error{code: CodeExhausted, message: "resource exhausted"}
	ErrCanceled           = &Error{code: CodeCanceled, message: "canceled"}
	ErrDeadlineExceeded   = &Error{code: CodeDeadlineExceeded, message: "deadline exceeded"}
	ErrUnavailable        = &Error{code: CodeUnavailable, message: "unavailable"}
	ErrInternal           = &Error{code: CodeInternal, message: "internal error"}
)

// Error is the canonical application error. It carries a stable code, an
// operator readable message, optional structured details and the wrapped cause.
type Error struct {
	code    Code
	message string
	details map[string]string
	cause   error
}

// New builds an error with the given code and message.
func New(code Code, message string) *Error {
	return &Error{code: code, message: message}
}

// Newf builds an error with a formatted message.
func Newf(code Code, format string, args ...any) *Error {
	return &Error{code: code, message: fmt.Sprintf(format, args...)}
}

// Wrap attaches a code and message to an existing cause. Wrapping a nil cause
// returns nil so callers can wrap unconditionally on return paths.
func Wrap(code Code, message string, cause error) *Error {
	if cause == nil {
		return nil
	}
	return &Error{code: code, message: message, cause: cause}
}

// Wrapf wraps a cause with a formatted message.
func Wrapf(code Code, cause error, format string, args ...any) *Error {
	if cause == nil {
		return nil
	}
	return &Error{code: code, message: fmt.Sprintf(format, args...), cause: cause}
}

// WithDetail returns a copy of the error with one additional structured detail.
// The receiver is never mutated so shared sentinels stay immutable.
func (e *Error) WithDetail(key, value string) *Error {
	if e == nil {
		return nil
	}
	clone := &Error{code: e.code, message: e.message, cause: e.cause}
	clone.details = make(map[string]string, len(e.details)+1)
	for k, v := range e.details {
		clone.details[k] = v
	}
	clone.details[key] = value
	return clone
}

// Code returns the stable classification.
func (e *Error) Code() Code {
	if e == nil {
		return CodeInternal
	}
	return e.code
}

// Message returns the operator readable message without the cause chain.
func (e *Error) Message() string {
	if e == nil {
		return ""
	}
	return e.message
}

// Details returns a copy of the structured details so callers cannot mutate the
// error after it has been returned.
func (e *Error) Details() map[string]string {
	if e == nil || len(e.details) == 0 {
		return nil
	}
	out := make(map[string]string, len(e.details))
	for k, v := range e.details {
		out[k] = v
	}
	return out
}

// Error implements the error interface and renders the full cause chain.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	var builder strings.Builder
	builder.WriteString(string(e.code))
	builder.WriteString(": ")
	builder.WriteString(e.message)
	if len(e.details) > 0 {
		keys := make([]string, 0, len(e.details))
		for k := range e.details {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		builder.WriteString(" (")
		for i, k := range keys {
			if i > 0 {
				builder.WriteString(", ")
			}
			builder.WriteString(k)
			builder.WriteString("=")
			builder.WriteString(e.details[k])
		}
		builder.WriteString(")")
	}
	if e.cause != nil {
		builder.WriteString(": ")
		builder.WriteString(e.cause.Error())
	}
	return builder.String()
}

// Unwrap exposes the wrapped cause to errors.Is and errors.As.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

// Is lets any *Error match the sentinel that shares its code.
func (e *Error) Is(target error) bool {
	if e == nil {
		return target == nil
	}
	other, ok := target.(*Error)
	if !ok {
		return false
	}
	return other.code == e.code
}

// CodeOf extracts the classification from an arbitrary error, walking the cause
// chain. Unclassified errors are reported as CodeInternal.
func CodeOf(err error) Code {
	if err == nil {
		return ""
	}
	var typed *Error
	if errors.As(err, &typed) {
		return typed.Code()
	}
	return CodeInternal
}

// MessageOf extracts the most specific application message from a chain.
func MessageOf(err error) string {
	if err == nil {
		return ""
	}
	var typed *Error
	if errors.As(err, &typed) {
		return typed.Message()
	}
	return "unexpected internal error"
}

// Demote re-labels a dependency failure as a business level error. Lookup helpers
// use it so a caller mistake is reported in the vocabulary of the workflow instead
// of in the vocabulary of the storage layer.
func Demote(code Code, message string, err error) *Error {
	if err == nil {
		return nil
	}
	demoted := &Error{code: code, message: message}
	if detail := MessageOf(err); detail != "" && detail != message {
		demoted.message = message + ": " + detail
	}
	return demoted
}

// DetailsOf extracts structured details from a chain.
func DetailsOf(err error) map[string]string {
	if err == nil {
		return nil
	}
	var typed *Error
	if errors.As(err, &typed) {
		return typed.Details()
	}
	return nil
}
