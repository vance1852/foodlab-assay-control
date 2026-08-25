package apperr_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
)

func TestSentinelMatchingKeepsTheCause(t *testing.T) {
	cause := errors.New("no rows in result set")
	err := apperr.Wrap(apperr.CodeNotFound, "sample unit was not found", cause)

	if !errors.Is(err, apperr.ErrNotFound) {
		t.Fatal("a wrapped error must match the sentinel of its code")
	}
	if errors.Is(err, apperr.ErrConflict) {
		t.Fatal("an error must not match a different sentinel")
	}
	if !errors.Is(err, cause) {
		t.Fatal("wrapping must preserve the original cause")
	}
	if !strings.Contains(err.Error(), "no rows in result set") {
		t.Fatalf("the rendered error must include the cause, got %q", err.Error())
	}
	if apperr.CodeOf(err) != apperr.CodeNotFound {
		t.Fatalf("unexpected code %q", apperr.CodeOf(err))
	}
	if apperr.MessageOf(err) != "sample unit was not found" {
		t.Fatalf("unexpected message %q", apperr.MessageOf(err))
	}
}

func TestWrappingNilReturnsNil(t *testing.T) {
	if err := apperr.Wrap(apperr.CodeInternal, "unused", nil); err != nil {
		t.Fatalf("wrapping nil must return nil, got %v", err)
	}
	if err := apperr.Wrapf(apperr.CodeInternal, nil, "unused %d", 1); err != nil {
		t.Fatalf("formatted wrapping of nil must return nil, got %v", err)
	}
	if apperr.CodeOf(nil) != "" {
		t.Fatal("a nil error has no code")
	}
}

func TestCodeSurvivesDeepChains(t *testing.T) {
	root := apperr.New(apperr.CodeExhausted, "retention slot has no free position")
	middle := fmt.Errorf("service layer: %w", root)
	outer := fmt.Errorf("transport layer: %w", middle)

	if apperr.CodeOf(outer) != apperr.CodeExhausted {
		t.Fatalf("the classification must survive plain wrapping, got %q", apperr.CodeOf(outer))
	}
	if !errors.Is(outer, apperr.ErrExhausted) {
		t.Fatal("the sentinel must still match through plain wrapping")
	}
}

func TestDetailsAreCopiedPerError(t *testing.T) {
	base := apperr.New(apperr.CodeConflict, "instrument is busy")
	first := base.WithDetail("instrument", "ICP-01")
	second := base.WithDetail("instrument", "GC-01")

	if len(base.Details()) != 0 {
		t.Fatal("adding a detail must not mutate the original error")
	}
	if first.Details()["instrument"] != "ICP-01" {
		t.Fatalf("unexpected first detail %v", first.Details())
	}
	if second.Details()["instrument"] != "GC-01" {
		t.Fatalf("unexpected second detail %v", second.Details())
	}

	snapshot := first.Details()
	snapshot["instrument"] = "tampered"
	if first.Details()["instrument"] != "ICP-01" {
		t.Fatal("the returned detail map must be a copy")
	}
	if !strings.Contains(first.Error(), "instrument=ICP-01") {
		t.Fatalf("details must be rendered, got %q", first.Error())
	}
}

func TestHTTPStatusMapping(t *testing.T) {
	cases := map[apperr.Code]int{
		apperr.CodeInvalidArgument:    http.StatusBadRequest,
		apperr.CodeUnauthenticated:    http.StatusUnauthorized,
		apperr.CodePermissionDenied:   http.StatusForbidden,
		apperr.CodeNotFound:           http.StatusNotFound,
		apperr.CodeConflict:           http.StatusConflict,
		apperr.CodeFailedPrecondition: http.StatusUnprocessableEntity,
		apperr.CodeExhausted:          http.StatusTooManyRequests,
		apperr.CodeDeadlineExceeded:   http.StatusGatewayTimeout,
		apperr.CodeUnavailable:        http.StatusServiceUnavailable,
		apperr.CodeInternal:           http.StatusInternalServerError,
	}
	for code, expected := range cases {
		if got := apperr.HTTPStatus(code); got != expected {
			t.Fatalf("code %q mapped to %d, expected %d", code, got, expected)
		}
	}
	if got := apperr.HTTPStatus(apperr.Code("brand_new_code")); got != http.StatusInternalServerError {
		t.Fatalf("an unknown code must map to 500, got %d", got)
	}
	if got := apperr.HTTPStatus(apperr.CodeCanceled); got != 499 {
		t.Fatalf("a client abort must not be reported as a server error, got %d", got)
	}
}

func TestContextFailuresStayDistinguishable(t *testing.T) {
	canceled := apperr.FromContextError(context.Canceled)
	if canceled == nil || canceled.Code() != apperr.CodeCanceled {
		t.Fatalf("expected a cancellation classification, got %v", canceled)
	}
	deadline := apperr.FromContextError(context.DeadlineExceeded)
	if deadline == nil || deadline.Code() != apperr.CodeDeadlineExceeded {
		t.Fatalf("expected a deadline classification, got %v", deadline)
	}
	if apperr.FromContextError(errors.New("disk full")) != nil {
		t.Fatal("a plain error must not be classified as a context failure")
	}
	wrapped := fmt.Errorf("repository: %w", context.Canceled)
	if converted := apperr.FromContextError(wrapped); converted == nil || converted.Code() != apperr.CodeCanceled {
		t.Fatalf("a wrapped cancellation must still be recognised, got %v", converted)
	}
}

func TestClassifyNormalisesUnknownErrors(t *testing.T) {
	classified := apperr.Classify(errors.New("driver exploded"))
	if classified.Code() != apperr.CodeInternal {
		t.Fatalf("an unclassified error must become internal, got %q", classified.Code())
	}
	if !strings.Contains(classified.Error(), "driver exploded") {
		t.Fatalf("classification must keep the cause, got %q", classified.Error())
	}
	if apperr.Classify(nil) != nil {
		t.Fatal("classifying nil must return nil")
	}

	original := apperr.New(apperr.CodePermissionDenied, "role may not issue reports")
	if apperr.Classify(original) != original {
		t.Fatal("an already classified error must be returned untouched")
	}
	if apperr.Classify(context.DeadlineExceeded).Code() != apperr.CodeDeadlineExceeded {
		t.Fatal("classification must keep context deadlines distinguishable")
	}
}

func TestNewfFormatsMessages(t *testing.T) {
	err := apperr.Newf(apperr.CodeFailedPrecondition, "request %s cannot move to %s", "SHFA01-RQ-1", "closed")
	if err.Message() != "request SHFA01-RQ-1 cannot move to closed" {
		t.Fatalf("unexpected message %q", err.Message())
	}
	if apperr.MessageOf(errors.New("raw")) != "unexpected internal error" {
		t.Fatal("an unclassified error must not leak its raw message as an application message")
	}
	if apperr.DetailsOf(errors.New("raw")) != nil {
		t.Fatal("an unclassified error carries no details")
	}
}
