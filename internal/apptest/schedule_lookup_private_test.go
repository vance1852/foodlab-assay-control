package apptest

import (
	"net/http"
	"testing"
)

// TestSchedulingUnknownReferenceIsReportedAsNotFound checks that a mistyped method
// or instrument code is answered as a missing reference instead of as a business
// state problem, and that a correct pairing still schedules.
func TestSchedulingUnknownReferenceIsReportedAsNotFound(t *testing.T) {
	h := newHarness(t)
	officer, analyst, _ := h.tokens()
	prepared := prepare(t, h, officer, "CL-LOOKUP-01", "dairy", "CHL-01")

	var unknownMethod errorEnvelope
	methodStatus := h.request(http.MethodPost, "/v1/test-assignments", analyst, map[string]any{
		"request_id":      prepared.Request.ID,
		"sample_unit_id":  prepared.SampleID,
		"method_code":     "GB5009-268-DAIRY-PBX",
		"instrument_code": "ICP-01",
	}, nil, &unknownMethod)
	if methodStatus != http.StatusNotFound {
		t.Fatalf("an unknown method code must be answered with 404, got %d (code %q, message %q)",
			methodStatus, unknownMethod.Error.Code, unknownMethod.Error.Message)
	}
	if unknownMethod.Error.Code != "not_found" {
		t.Fatalf("expected the not_found code for an unknown method, got %q", unknownMethod.Error.Code)
	}

	var unknownInstrument errorEnvelope
	instrumentStatus := h.request(http.MethodPost, "/v1/test-assignments", analyst, map[string]any{
		"request_id":      prepared.Request.ID,
		"sample_unit_id":  prepared.SampleID,
		"method_code":     "GB5009-268-DAIRY-PB",
		"instrument_code": "ICP-99",
	}, nil, &unknownInstrument)
	if instrumentStatus != http.StatusNotFound {
		t.Fatalf("an unknown instrument code must be answered with 404, got %d (code %q, message %q)",
			instrumentStatus, unknownInstrument.Error.Code, unknownInstrument.Error.Message)
	}
	if unknownInstrument.Error.Code != "not_found" {
		t.Fatalf("expected the not_found code for an unknown instrument, got %q", unknownInstrument.Error.Code)
	}

	var scheduled scheduleFixture
	okStatus := h.request(http.MethodPost, "/v1/test-assignments", analyst, map[string]any{
		"request_id":      prepared.Request.ID,
		"sample_unit_id":  prepared.SampleID,
		"method_code":     "GB5009-268-DAIRY-PB",
		"instrument_code": "ICP-01",
	}, nil, &scheduled)
	if okStatus != http.StatusCreated {
		t.Fatalf("a correct method and instrument pairing must still schedule, got %d", okStatus)
	}
	if scheduled.Assignment.ID == 0 || scheduled.Instrument.Code != "ICP-01" {
		t.Fatalf("unexpected scheduling result: %+v", scheduled)
	}
}
