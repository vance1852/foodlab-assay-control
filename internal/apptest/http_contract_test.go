package apptest

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
	"github.com/vance1852/foodlab-assay-control/internal/idempotency"
	"github.com/vance1852/foodlab-assay-control/internal/middleware"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
)

func TestHealthAndReadinessProbes(t *testing.T) {
	h := newHarness(t)

	live := h.rawRequest(http.MethodGet, "/healthz", "", "", nil)
	if live.Code != http.StatusOK {
		t.Fatalf("liveness probe returned %d", live.Code)
	}
	var livePayload struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(live.Body.Bytes(), &livePayload); err != nil {
		t.Fatalf("decode liveness body: %v", err)
	}
	if livePayload.Status != "alive" {
		t.Fatalf("unexpected liveness payload %q", livePayload.Status)
	}

	ready := h.rawRequest(http.MethodGet, "/readyz", "", "", nil)
	if ready.Code != http.StatusOK {
		t.Fatalf("readiness probe returned %d", ready.Code)
	}
	var readyPayload struct {
		Status  string `json:"status"`
		Version int    `json:"schema_version"`
	}
	if err := json.Unmarshal(ready.Body.Bytes(), &readyPayload); err != nil {
		t.Fatalf("decode readiness body: %v", err)
	}
	if readyPayload.Status != "ready" {
		t.Fatalf("unexpected readiness payload %q", readyPayload.Status)
	}
	if readyPayload.Version < 2 {
		t.Fatalf("readiness must report the applied schema version, got %d", readyPayload.Version)
	}
}

func TestAuthenticationIsRequiredAndCorrelated(t *testing.T) {
	h := newHarness(t)

	anonymous := h.rawRequest(http.MethodGet, "/v1/assay-requests", "", "", nil)
	if anonymous.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without a token, got %d", anonymous.Code)
	}
	if anonymous.Header().Get(middleware.HeaderRequestID) == "" {
		t.Fatal("every response must carry a correlation identifier")
	}

	malformed := h.rawRequest(http.MethodGet, "/v1/assay-requests", "", "", map[string]string{
		"Authorization": "Token abc",
	})
	if malformed.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for a non bearer scheme, got %d", malformed.Code)
	}

	unknown := h.rawRequest(http.MethodGet, "/v1/assay-requests", "not-a-real-token", "", nil)
	if unknown.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for an unknown token, got %d", unknown.Code)
	}
}

func TestClientSuppliedRequestIDIsEchoed(t *testing.T) {
	h := newHarness(t)
	recorder := h.rawRequest(http.MethodGet, "/healthz", "", "", map[string]string{
		middleware.HeaderRequestID: "trace-food-9182",
	})
	if got := recorder.Header().Get(middleware.HeaderRequestID); got != "trace-food-9182" {
		t.Fatalf("expected the supplied correlation id to be echoed, got %q", got)
	}
}

func TestLogoutRevokesTokenImmediately(t *testing.T) {
	h := newHarness(t)
	token := h.login("intake.officer")

	if status := h.request(http.MethodGet, "/v1/auth/session", token, nil, nil, nil); status != http.StatusOK {
		t.Fatalf("session lookup before logout returned %d", status)
	}
	if status := h.request(http.MethodPost, "/v1/auth/logout", token, map[string]any{}, nil, nil); status != http.StatusNoContent {
		t.Fatalf("logout returned an unexpected status %d", status)
	}

	var envelope errorEnvelope
	status := h.request(http.MethodGet, "/v1/auth/session", token, nil, nil, &envelope)
	h.expectError(http.StatusUnauthorized, "unauthenticated", status, envelope)
}

func TestOlderTokenIsFencedByLogout(t *testing.T) {
	h := newHarness(t)
	first := h.login("intake.officer")
	second := h.login("intake.officer")

	if status := h.request(http.MethodPost, "/v1/auth/logout", second, map[string]any{}, nil, nil); status != http.StatusNoContent {
		t.Fatalf("logout returned an unexpected status %d", status)
	}

	var envelope errorEnvelope
	status := h.request(http.MethodGet, "/v1/auth/session", first, nil, nil, &envelope)
	h.expectError(http.StatusUnauthorized, "unauthenticated", status, envelope)
}

func TestExpiredSessionIsRejected(t *testing.T) {
	h := newHarness(t)
	token := h.login("intake.officer")

	h.clock.Advance(2 * time.Hour)
	var envelope errorEnvelope
	status := h.request(http.MethodGet, "/v1/auth/session", token, nil, nil, &envelope)
	h.expectError(http.StatusUnauthorized, "unauthenticated", status, envelope)
	if envelope.Error.Message != "session has expired" {
		t.Fatalf("expected an expiry message, got %q", envelope.Error.Message)
	}
}

func TestWrongPasswordAndUnknownAccountLookAlike(t *testing.T) {
	h := newHarness(t)

	var wrongPassword errorEnvelope
	status := h.request(http.MethodPost, "/v1/auth/login", "", map[string]string{
		"laboratory_code": "SHFA01",
		"username":        "intake.officer",
		"password":        "not-the-password",
	}, nil, &wrongPassword)
	h.expectError(http.StatusUnauthorized, "unauthenticated", status, wrongPassword)

	var unknownUser errorEnvelope
	status = h.request(http.MethodPost, "/v1/auth/login", "", map[string]string{
		"laboratory_code": "SHFA01",
		"username":        "ghost.officer",
		"password":        bootstrapPassword,
	}, nil, &unknownUser)
	h.expectError(http.StatusUnauthorized, "unauthenticated", status, unknownUser)

	if wrongPassword.Error.Message != unknownUser.Error.Message {
		t.Fatalf("login failures must not distinguish accounts: %q vs %q",
			wrongPassword.Error.Message, unknownUser.Error.Message)
	}
}

func TestSessionDescribesCapabilities(t *testing.T) {
	h := newHarness(t)
	reviewer := h.login("quality.reviewer")

	var response struct {
		Role         string   `json:"role"`
		Capabilities []string `json:"capabilities"`
	}
	if status := h.request(http.MethodGet, "/v1/auth/session", reviewer, nil, nil, &response); status != http.StatusOK {
		t.Fatalf("session lookup returned %d", status)
	}
	if response.Role != "quality_reviewer" {
		t.Fatalf("unexpected role %q", response.Role)
	}
	found := false
	for _, capability := range response.Capabilities {
		if capability == "report:issue" {
			found = true
		}
	}
	if !found {
		t.Fatalf("a reviewer must be allowed to issue reports, got %v", response.Capabilities)
	}
}

func TestUnknownFieldsAndMalformedBodiesRejected(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")

	unknownField := h.rawRequest(http.MethodPost, "/v1/assay-requests", intake,
		`{"client_code":"CL-3001","product_name":"milk","food_category":"dairy","priority":"routine","unexpected":true}`, nil)
	if unknownField.Code != http.StatusBadRequest {
		t.Fatalf("an unknown field must be rejected, got %d", unknownField.Code)
	}

	broken := h.rawRequest(http.MethodPost, "/v1/assay-requests", intake, `{"client_code":`, nil)
	if broken.Code != http.StatusBadRequest {
		t.Fatalf("malformed JSON must be rejected, got %d", broken.Code)
	}

	empty := h.rawRequest(http.MethodPost, "/v1/assay-requests", intake, "", nil)
	if empty.Code != http.StatusBadRequest {
		t.Fatalf("an empty body must be rejected, got %d", empty.Code)
	}

	trailing := h.rawRequest(http.MethodPost, "/v1/assay-requests", intake,
		`{"client_code":"CL-3001","client_name":"A","product_name":"milk","food_category":"dairy","priority":"routine"}{}`, nil)
	if trailing.Code != http.StatusBadRequest {
		t.Fatalf("a trailing document must be rejected, got %d", trailing.Code)
	}
}

func TestPathParametersMustBePositiveIntegers(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")

	var envelope errorEnvelope
	status := h.request(http.MethodGet, "/v1/assay-requests/abc", intake, nil, nil, &envelope)
	h.expectError(http.StatusBadRequest, "invalid_argument", status, envelope)

	envelope = errorEnvelope{}
	status = h.request(http.MethodGet, "/v1/assay-requests/0", intake, nil, nil, &envelope)
	h.expectError(http.StatusBadRequest, "invalid_argument", status, envelope)

	envelope = errorEnvelope{}
	status = h.request(http.MethodGet, "/v1/assay-requests/999999", intake, nil, nil, &envelope)
	h.expectError(http.StatusNotFound, "not_found", status, envelope)
}

func TestListingSupportsFilterSortAndPaging(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")

	for i := 0; i < 5; i++ {
		created := h.createRequest(intake, "CL-3100", "dairy", "routine")
		if i < 2 {
			h.registerSample(intake, created.ID, "CHL-01", 200)
			h.acceptRequest(intake, created.ID)
		}
	}
	h.createRequest(intake, "CL-3100", "grain", "routine")

	var firstPage struct {
		Items    []requestFixture `json:"items"`
		Total    int              `json:"total"`
		Page     int              `json:"page"`
		PageSize int              `json:"page_size"`
	}
	if status := h.request(http.MethodGet, "/v1/assay-requests?page=1&page_size=2&sort=code&order=asc", intake, nil, nil, &firstPage); status != http.StatusOK {
		t.Fatalf("listing returned an unexpected status")
	}
	if firstPage.Total != 6 {
		t.Fatalf("expected six requests in total, got %d", firstPage.Total)
	}
	if len(firstPage.Items) != 2 {
		t.Fatalf("expected a page of two items, got %d", len(firstPage.Items))
	}
	if firstPage.Items[0].Code > firstPage.Items[1].Code {
		t.Fatalf("ascending sort violated: %q then %q", firstPage.Items[0].Code, firstPage.Items[1].Code)
	}

	var accepted struct {
		Items []requestFixture `json:"items"`
		Total int              `json:"total"`
	}
	if status := h.request(http.MethodGet, "/v1/assay-requests?status=accepted", intake, nil, nil, &accepted); status != http.StatusOK {
		t.Fatal("status filter returned an unexpected status")
	}
	if accepted.Total != 2 || len(accepted.Items) != 2 {
		t.Fatalf("expected two accepted requests, got total %d and %d items", accepted.Total, len(accepted.Items))
	}
	for _, item := range accepted.Items {
		if item.Status != string(assay.StatusAccepted) {
			t.Fatalf("status filter leaked %q", item.Status)
		}
	}

	var byCategory struct {
		Total int `json:"total"`
	}
	if status := h.request(http.MethodGet, "/v1/assay-requests?category=grain", intake, nil, nil, &byCategory); status != http.StatusOK {
		t.Fatal("category filter returned an unexpected status")
	}
	if byCategory.Total != 1 {
		t.Fatalf("expected one grain request, got %d", byCategory.Total)
	}

	var descending struct {
		Items []requestFixture `json:"items"`
	}
	if status := h.request(http.MethodGet, "/v1/assay-requests?sort=code&order=desc&page_size=6", intake, nil, nil, &descending); status != http.StatusOK {
		t.Fatal("descending sort returned an unexpected status")
	}
	for i := 1; i < len(descending.Items); i++ {
		if descending.Items[i-1].Code < descending.Items[i].Code {
			t.Fatalf("descending sort violated at %d", i)
		}
	}
}

func TestListingRejectsUnsupportedQueryParameters(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")

	cases := []struct {
		query string
		code  string
	}{
		{"?page=0", "invalid_argument"},
		{"?page=abc", "invalid_argument"},
		{"?page_size=500", "invalid_argument"},
		{"?sort=secret_column", "invalid_argument"},
		{"?order=sideways", "invalid_argument"},
		{"?status=archived", "invalid_argument"},
	}
	for _, testCase := range cases {
		var envelope errorEnvelope
		status := h.request(http.MethodGet, "/v1/assay-requests"+testCase.query, intake, nil, nil, &envelope)
		h.expectError(http.StatusBadRequest, testCase.code, status, envelope)
	}
}

func TestIdempotencyKeyReplaysFirstResponse(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	headers := map[string]string{idempotency.HeaderName: "intake-key-7781"}

	payload := map[string]any{
		"client_code":   "CL-3200",
		"client_name":   "Hongyuan Dairy",
		"product_name":  "drinking yogurt 250ml",
		"food_category": "dairy",
		"priority":      "routine",
	}

	var first requestFixture
	if status := h.request(http.MethodPost, "/v1/assay-requests", intake, payload, headers, &first); status != http.StatusCreated {
		t.Fatalf("first submission returned an unexpected status")
	}

	var replay requestFixture
	status := h.request(http.MethodPost, "/v1/assay-requests", intake, payload, headers, &replay)
	if status != http.StatusOK {
		t.Fatalf("a replay must return 200, got %d", status)
	}
	if replay.ID != first.ID || replay.Code != first.Code {
		t.Fatalf("a replay must return the original request: %d/%s vs %d/%s",
			replay.ID, replay.Code, first.ID, first.Code)
	}

	var page struct {
		Total int `json:"total"`
	}
	if status := h.request(http.MethodGet, "/v1/assay-requests", intake, nil, nil, &page); status != http.StatusOK {
		t.Fatal("listing returned an unexpected status")
	}
	if page.Total != 1 {
		t.Fatalf("a replay must not create a second request, got %d", page.Total)
	}
}

func TestIdempotencyKeyRejectsDifferentPayload(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	headers := map[string]string{idempotency.HeaderName: "intake-key-9001"}

	if status := h.request(http.MethodPost, "/v1/assay-requests", intake, map[string]any{
		"client_code":   "CL-3300",
		"client_name":   "Jinhu Aquatic",
		"product_name":  "frozen shrimp 1kg",
		"food_category": "aquatic_product",
		"priority":      "routine",
	}, headers, nil); status != http.StatusCreated {
		t.Fatal("first submission returned an unexpected status")
	}

	var envelope errorEnvelope
	status := h.request(http.MethodPost, "/v1/assay-requests", intake, map[string]any{
		"client_code":   "CL-3300",
		"client_name":   "Jinhu Aquatic",
		"product_name":  "frozen squid 1kg",
		"food_category": "aquatic_product",
		"priority":      "routine",
	}, headers, &envelope)
	h.expectError(http.StatusConflict, "conflict", status, envelope)
}

func TestIdempotencyScopeIsPerEndpoint(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	headers := map[string]string{idempotency.HeaderName: "shared-key-4242"}

	var created requestFixture
	if status := h.request(http.MethodPost, "/v1/assay-requests", intake, map[string]any{
		"client_code":   "CL-3400",
		"client_name":   "Lvye Vegetables",
		"product_name":  "spinach 500g",
		"food_category": "vegetable",
		"priority":      "routine",
	}, headers, &created); status != http.StatusCreated {
		t.Fatal("request creation returned an unexpected status")
	}

	// The same key on a different endpoint must not be treated as a replay.
	registered := sampleFixture{}
	status := h.request(http.MethodPost, requestPath(created.ID, "samples"), intake, map[string]any{
		"description": "leaf bundle",
		"mass_grams":  300,
		"slot_code":   "AMB-01",
	}, headers, &registered)
	if status != http.StatusCreated {
		t.Fatalf("expected the sample registration to proceed, got %d", status)
	}
	if registered.Sample.ID == 0 {
		t.Fatal("expected a stored sample unit")
	}
}

// TestIdempotencyKeyRejectsRetryWhileSubmissionIsInFlight reproduces the
// reported incident: the intake desk resubmits with the same key before the
// first submission produced a result. The retry must be rejected as a conflict
// and must not create a second commission. The in flight reservation is seeded
// directly because the handler always completes a successful submission, so an
// unresolved record is what a slow or interrupted first submission leaves
// behind.
func TestIdempotencyKeyRejectsRetryWhileSubmissionIsInFlight(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	const key = "intake-key-inflight-5512"

	payload := map[string]any{
		"client_code":   "CL-3500",
		"client_name":   "Mingyuan Dairy",
		"product_name":  "pasteurised milk 950ml",
		"food_category": "dairy",
		"priority":      "routine",
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("encode payload: %v", err)
	}

	// Seed an unresolved reservation exactly as an interrupted first submission
	// would leave it: in progress, with no response body stored yet.
	now := h.clock.Now()
	record := repository.IdempotencyRecord{
		LaboratoryID: h.laboratoryID(),
		Method:       http.MethodPost,
		Path:         "/v1/assay-requests",
		Key:          key,
		Fingerprint:  idempotency.Fingerprint(encoded),
		Status:       "in_progress",
		CreatedAt:    now,
	}
	if _, _, err := h.store().Idempotency().Reserve(context.Background(), record); err != nil {
		t.Fatalf("seed in flight reservation: %v", err)
	}

	var envelope errorEnvelope
	status := h.request(http.MethodPost, "/v1/assay-requests", intake, payload,
		map[string]string{idempotency.HeaderName: key}, &envelope)
	h.expectError(http.StatusConflict, "conflict", status, envelope)

	var page struct {
		Total int `json:"total"`
	}
	if status := h.request(http.MethodGet, "/v1/assay-requests", intake, nil, nil, &page); status != http.StatusOK {
		t.Fatal("listing returned an unexpected status")
	}
	if page.Total != 0 {
		t.Fatalf("a rejected retry must not create a request, got %d", page.Total)
	}
}

// TestIdempotencyKeyReplaysResultAfterCompletion confirms that once the first
// submission completed, a retry replays the stored result instead of rejecting.
func TestIdempotencyKeyReplaysResultAfterCompletion(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	headers := map[string]string{idempotency.HeaderName: "intake-key-complete-6623"}

	payload := map[string]any{
		"client_code":   "CL-3600",
		"client_name":   "Hexin Dairy",
		"product_name":  "drinking yogurt 250ml",
		"food_category": "dairy",
		"priority":      "routine",
	}

	var first requestFixture
	if status := h.request(http.MethodPost, "/v1/assay-requests", intake, payload, headers, &first); status != http.StatusCreated {
		t.Fatalf("first submission returned an unexpected status: %d", status)
	}

	// A new key still registers a distinct commission, proving the guard does
	// not over reach into unrelated submissions.
	var second requestFixture
	if status := h.request(http.MethodPost, "/v1/assay-requests", intake, payload,
		map[string]string{idempotency.HeaderName: "intake-key-complete-6624"}, &second); status != http.StatusCreated {
		t.Fatalf("a new key must register a new request, got %d", status)
	}
	if second.ID == first.ID {
		t.Fatal("a new key must not reuse the first request id")
	}

	var replay requestFixture
	status := h.request(http.MethodPost, "/v1/assay-requests", intake, payload, headers, &replay)
	if status != http.StatusOK {
		t.Fatalf("a replay of a completed submission must return 200, got %d", status)
	}
	if replay.ID != first.ID || replay.Code != first.Code {
		t.Fatalf("a replay must return the original request: %d/%s vs %d/%s",
			replay.ID, replay.Code, first.ID, first.Code)
	}

	var page struct {
		Total int `json:"total"`
	}
	if status := h.request(http.MethodGet, "/v1/assay-requests", intake, nil, nil, &page); status != http.StatusOK {
		t.Fatal("listing returned an unexpected status")
	}
	if page.Total != 2 {
		t.Fatalf("expected the two distinct submissions, got %d", page.Total)
	}
}

func TestUnknownRouteAndMethodHandling(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")

	missing := h.rawRequest(http.MethodGet, "/v1/unknown", intake, "", nil)
	if missing.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for an unknown route, got %d", missing.Code)
	}

	wrongMethod := h.rawRequest(http.MethodDelete, "/v1/assay-requests", intake, "", nil)
	if wrongMethod.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for an unsupported method, got %d", wrongMethod.Code)
	}
}
