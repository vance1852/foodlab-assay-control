package apptest

import (
	"context"
	"net/http"
	"testing"

	"github.com/vance1852/foodlab-assay-control/internal/domain/analysis"
)

// TestAnalystCannotAdjudicateRetestAfterReadingOwnSession checks that reading the
// own session summary does not widen what an analyst may do: only the quality
// reviewer may close a retest order raised by an out-of-limit finding.
func TestAnalystCannotAdjudicateRetestAfterReadingOwnSession(t *testing.T) {
	h := newHarness(t)
	officer, analyst, reviewer := h.tokens()
	prepared := prepare(t, h, officer, "CL-GUARD-01", "grain", "AMB-01")

	scheduled := h.schedule(analyst, prepared.Request.ID, prepared.SampleID, "GB5009-22-GRAIN-AFB1", "LC-01")
	recorded := h.record(analyst, scheduled.Assignment.ID, 7.6, "ug/kg", true)
	if recorded.Retest == nil {
		t.Fatalf("an out-of-limit finding must open a retest order, got %+v", recorded.Result)
	}
	if recorded.Retest.Status != string(analysis.RetestOpen) {
		t.Fatalf("expected an open retest order, got %q", recorded.Retest.Status)
	}

	var session struct {
		Role         string   `json:"role"`
		Capabilities []string `json:"capabilities"`
	}
	if status := h.request(http.MethodGet, "/v1/auth/session", analyst, nil, nil, &session); status != http.StatusOK {
		t.Fatalf("the analyst must be able to read the own session, got status %d", status)
	}
	if session.Role != "lab_analyst" {
		t.Fatalf("unexpected role in the analyst session summary: %q", session.Role)
	}
	for _, capability := range session.Capabilities {
		if capability == "retest:resolve" {
			t.Fatalf("the analyst session summary must not advertise retest adjudication: %v", session.Capabilities)
		}
	}

	resolvePath := requestPath(prepared.Request.ID, "retests/"+itoa(recorded.Retest.ID)+"/resolve")
	var denied errorEnvelope
	deniedStatus := h.request(http.MethodPost, resolvePath, analyst, map[string]any{
		"resolved":   true,
		"resolution": "analyst tries to close the finding",
	}, nil, &denied)
	if deniedStatus != http.StatusForbidden {
		t.Fatalf("an analyst must not adjudicate a retest order, got status %d (code %q)", deniedStatus, denied.Error.Code)
	}
	if denied.Error.Code != "permission_denied" {
		t.Fatalf("expected permission_denied for the analyst, got %q", denied.Error.Code)
	}

	orders, err := h.store().Analysis().RetestOrdersByRequest(context.Background(), h.laboratoryID(), prepared.Request.ID)
	if err != nil {
		t.Fatalf("read retest orders: %v", err)
	}
	if len(orders) != 1 || !orders[0].Pending() {
		t.Fatalf("the retest order must stay pending after the denied attempt: %+v", orders)
	}

	var resolved retestFixture
	if status := h.request(http.MethodPost, resolvePath, reviewer, map[string]any{
		"resolved":   true,
		"resolution": "second portion confirmed the finding and the client was informed",
	}, nil, &resolved); status != http.StatusOK {
		t.Fatalf("the quality reviewer must still be able to adjudicate the retest, got status %d", status)
	}
	if resolved.Status != string(analysis.RetestResolved) {
		t.Fatalf("expected a resolved retest order, got %q", resolved.Status)
	}
}
