// Package apptest holds the integration tests of the platform. They exercise the
// real SQLite database, the real HTTP router and the real services; only the clock
// and the notification destination are replaced so the assertions stay
// deterministic.
package apptest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/app"
	"github.com/vance1852/foodlab-assay-control/internal/clock"
	"github.com/vance1852/foodlab-assay-control/internal/config"
	"github.com/vance1852/foodlab-assay-control/internal/domain/notify"
	"github.com/vance1852/foodlab-assay-control/internal/domain/retention"
	"github.com/vance1852/foodlab-assay-control/internal/logging"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
	"github.com/vance1852/foodlab-assay-control/internal/worker"
)

const bootstrapPassword = "Assay#Bootstrap2026"

// anchor is the fixed instant every test starts from.
var anchor = time.Date(2026, 8, 25, 9, 0, 0, 0, clock.Zone())

// scriptedDeliverer is a notification destination that tests can steer.
type scriptedDeliverer struct {
	mu        sync.Mutex
	delivered []notify.Job
	failures  []error
}

// Deliver records the job and returns the next scripted failure, if any.
func (d *scriptedDeliverer) Deliver(ctx context.Context, job notify.Job) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.failures) > 0 {
		err := d.failures[0]
		d.failures = d.failures[1:]
		if err != nil {
			return err
		}
	}
	d.delivered = append(d.delivered, job)
	return nil
}

// failNext scripts the outcome of the following deliveries.
func (d *scriptedDeliverer) failNext(errs ...error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.failures = append(d.failures, errs...)
}

// count reports how many jobs were delivered successfully.
func (d *scriptedDeliverer) count() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.delivered)
}

// kinds returns the delivered notification kinds in order.
func (d *scriptedDeliverer) kinds() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0, len(d.delivered))
	for _, job := range d.delivered {
		out = append(out, job.Kind)
	}
	return out
}

// harness owns one fully wired application backed by a temporary database.
type harness struct {
	t         *testing.T
	app       *app.Application
	clock     *clock.Fixed
	deliverer *scriptedDeliverer
	dbPath    string
	cfg       config.Config
}

// newHarness builds the application with a deterministic clock and a scripted
// notification destination.
func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessAt(t, filepath.Join(t.TempDir(), "assay.sqlite"))
}

// newHarnessAt builds the application against a specific database file, which lets
// the persistence tests reopen the same file.
func newHarnessAt(t *testing.T, dbPath string) *harness {
	t.Helper()
	cfg := testConfig(dbPath)
	fixed := clock.NewFixed(anchor)
	deliverer := &scriptedDeliverer{}
	logger := logging.New(io.Discard, logging.LevelError)

	application, err := app.New(context.Background(), cfg, app.Options{
		Clock:     fixed,
		Deliverer: deliverer,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("build application: %v", err)
	}
	h := &harness{t: t, app: application, clock: fixed, deliverer: deliverer, dbPath: dbPath, cfg: cfg}
	t.Cleanup(func() {
		if err := application.Close(); err != nil {
			t.Errorf("close application: %v", err)
		}
	})
	return h
}

// testConfig builds a validated configuration for tests.
func testConfig(dbPath string) config.Config {
	return config.Config{
		Environment:       "test",
		HTTPAddr:          "127.0.0.1:0",
		DatabasePath:      dbPath,
		LogLevel:          "error",
		SessionTTL:        2 * time.Hour,
		ReadTimeout:       5 * time.Second,
		WriteTimeout:      5 * time.Second,
		ShutdownTimeout:   5 * time.Second,
		WorkerInterval:    50 * time.Millisecond,
		WorkerLeaseTTL:    2 * time.Second,
		WorkerBatchSize:   8,
		WorkerMaxRetries:  3,
		BootstrapEnabled:  true,
		BootstrapPassword: bootstrapPassword,
	}
}

// store exposes the repository for direct assertions and fixtures.
func (h *harness) store() repository.Store {
	return h.app.Store
}

// login signs a seeded account in and returns its bearer token.
func (h *harness) login(username string) string {
	h.t.Helper()
	var response struct {
		Token string `json:"token"`
		Role  string `json:"role"`
	}
	status := h.request(http.MethodPost, "/v1/auth/login", "", map[string]string{
		"laboratory_code": app.DefaultLaboratoryCode,
		"username":        username,
		"password":        bootstrapPassword,
	}, nil, &response)
	if status != http.StatusOK {
		h.t.Fatalf("login %s: unexpected status %d", username, status)
	}
	if response.Token == "" {
		h.t.Fatalf("login %s returned an empty token", username)
	}
	return response.Token
}

// tokens signs in all three roles at once.
func (h *harness) tokens() (intake string, analyst string, reviewer string) {
	h.t.Helper()
	return h.login("intake.officer"), h.login("lab.analyst"), h.login("quality.reviewer")
}

// request performs one HTTP call against the real router.
func (h *harness) request(
	method, path, token string,
	body any,
	headers map[string]string,
	target any,
) int {
	h.t.Helper()
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			h.t.Fatalf("encode request body: %v", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req := httptest.NewRequest(method, path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	h.app.Handler.ServeHTTP(recorder, req)

	if target != nil && recorder.Body.Len() > 0 {
		if err := json.Unmarshal(recorder.Body.Bytes(), target); err != nil {
			h.t.Fatalf("decode response for %s %s: %v (body: %s)", method, path, err, recorder.Body.String())
		}
	}
	return recorder.Code
}

// rawRequest performs one HTTP call and returns the recorder for header checks.
func (h *harness) rawRequest(method, path, token string, rawBody string, headers map[string]string) *httptest.ResponseRecorder {
	h.t.Helper()
	var reader io.Reader
	if rawBody != "" {
		reader = bytes.NewReader([]byte(rawBody))
	}
	req := httptest.NewRequest(method, path, reader)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	recorder := httptest.NewRecorder()
	h.app.Handler.ServeHTTP(recorder, req)
	return recorder
}

// errorEnvelope is the shared error body used by assertions.
type errorEnvelope struct {
	Error struct {
		Code      string            `json:"code"`
		Message   string            `json:"message"`
		RequestID string            `json:"request_id"`
		Details   map[string]string `json:"details"`
	} `json:"error"`
}

// expectError asserts that a call fails with the given status and code.
func (h *harness) expectError(status int, code string, gotStatus int, envelope errorEnvelope) {
	h.t.Helper()
	if gotStatus != status {
		h.t.Fatalf("expected status %d, got %d (code %q, message %q)",
			status, gotStatus, envelope.Error.Code, envelope.Error.Message)
	}
	if envelope.Error.Code != code {
		h.t.Fatalf("expected error code %q, got %q (message %q)", code, envelope.Error.Code, envelope.Error.Message)
	}
	if envelope.Error.RequestID == "" {
		h.t.Fatalf("error body for code %q is missing the request id", code)
	}
}

// requestFixture is the wire shape of an inspection request.
type requestFixture struct {
	ID            int64  `json:"id"`
	Code          string `json:"code"`
	Status        string `json:"status"`
	Version       int64  `json:"version"`
	Priority      string `json:"priority"`
	IntakeChannel string `json:"intake_channel"`
	DueAt         string `json:"due_at"`
	ReportNo      string `json:"report_no"`
	Overdue       bool   `json:"overdue"`
}

// createRequest registers an inspection request through the API.
func (h *harness) createRequest(token, clientCode, category, priority string) requestFixture {
	h.t.Helper()
	var created requestFixture
	status := h.request(http.MethodPost, "/v1/assay-requests", token, map[string]any{
		"client_code":    clientCode,
		"client_name":    "Yuanhe Food Manufacturing",
		"contact_name":   "Chen Li",
		"contact_phone":  "021-58000000",
		"product_name":   "pasteurised milk 950ml",
		"food_category":  category,
		"batch_no":       "B2026-0825",
		"priority":       priority,
		"intake_channel": "courier",
	}, nil, &created)
	if status != http.StatusCreated {
		h.t.Fatalf("create request: unexpected status %d", status)
	}
	return created
}

// sampleFixture is the wire shape of a registered sample unit.
type sampleFixture struct {
	Sample struct {
		ID       int64  `json:"id"`
		Code     string `json:"code"`
		Status   string `json:"status"`
		SlotID   int64  `json:"slot_id"`
		StoredAt string `json:"stored_at"`
	} `json:"sample"`
	Slot struct {
		Code      string `json:"code"`
		Capacity  int    `json:"capacity"`
		UsedCount int    `json:"used_count"`
		Free      int    `json:"free"`
		Status    string `json:"status"`
	} `json:"slot"`
}

// registerSample stores one sample unit for a request.
func (h *harness) registerSample(token string, requestID int64, slotCode string, mass int) sampleFixture {
	h.t.Helper()
	var registered sampleFixture
	status := h.request(http.MethodPost, requestPath(requestID, "samples"), token, map[string]any{
		"description": "retail carton, sealed",
		"mass_grams":  mass,
		"slot_code":   slotCode,
	}, nil, &registered)
	if status != http.StatusCreated {
		h.t.Fatalf("register sample: unexpected status %d", status)
	}
	return registered
}

// acceptRequest moves a request from draft to accepted.
func (h *harness) acceptRequest(token string, requestID int64) requestFixture {
	h.t.Helper()
	var accepted requestFixture
	status := h.request(http.MethodPost, requestPath(requestID, "accept"), token, map[string]any{}, nil, &accepted)
	if status != http.StatusOK {
		h.t.Fatalf("accept request: unexpected status %d", status)
	}
	return accepted
}

// scheduleFixture is the wire shape of a scheduled assay.
type scheduleFixture struct {
	Assignment struct {
		ID      int64  `json:"id"`
		Status  string `json:"status"`
		Attempt int    `json:"attempt"`
		Version int64  `json:"version"`
		DueAt   string `json:"due_at"`
	} `json:"assignment"`
	Instrument struct {
		Code               string `json:"code"`
		Status             string `json:"status"`
		ActiveAssignmentID int64  `json:"active_assignment_id"`
	} `json:"instrument"`
	Request requestFixture `json:"request"`
}

// schedule reserves an instrument for one sample unit and method.
func (h *harness) schedule(token string, requestID, sampleID int64, method, instrument string) scheduleFixture {
	h.t.Helper()
	var scheduled scheduleFixture
	status := h.request(http.MethodPost, "/v1/test-assignments", token, map[string]any{
		"request_id":      requestID,
		"sample_unit_id":  sampleID,
		"method_code":     method,
		"instrument_code": instrument,
	}, nil, &scheduled)
	if status != http.StatusCreated {
		h.t.Fatalf("schedule assay: unexpected status %d", status)
	}
	return scheduled
}

// recordFixture is the wire shape of a recorded measurement.
type recordFixture struct {
	Assignment struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
	} `json:"assignment"`
	Result struct {
		ID            int64   `json:"id"`
		MeasuredValue float64 `json:"measured_value"`
		Verdict       string  `json:"verdict"`
		ControlPassed bool    `json:"control_passed"`
	} `json:"result"`
	Retest *struct {
		ID     int64  `json:"id"`
		Status string `json:"status"`
		Reason string `json:"reason"`
	} `json:"retest"`
}

// record stores a measurement for an assignment.
func (h *harness) record(token string, assignmentID int64, value float64, unit string, controlPassed bool) recordFixture {
	h.t.Helper()
	var recorded recordFixture
	status := h.request(http.MethodPost, assignmentPath(assignmentID, "result"), token, map[string]any{
		"measured_value": value,
		"unit":           unit,
		"control_passed": controlPassed,
		"remark":         "duplicate injection averaged",
	}, nil, &recorded)
	if status != http.StatusCreated {
		h.t.Fatalf("record result: unexpected status %d", status)
	}
	return recorded
}

// reviewFixture is the wire shape of a review outcome.
type reviewFixture struct {
	Assignment struct {
		ID      int64  `json:"id"`
		Status  string `json:"status"`
		Attempt int    `json:"attempt"`
	} `json:"assignment"`
	Result struct {
		ID         int64  `json:"id"`
		ReviewedAt string `json:"reviewed_at"`
	} `json:"result"`
	Request requestFixture `json:"request"`
}

// review accepts or rejects a measurement.
func (h *harness) review(token string, assignmentID int64, accept bool, note string) reviewFixture {
	h.t.Helper()
	var reviewed reviewFixture
	status := h.request(http.MethodPost, assignmentPath(assignmentID, "review"), token, map[string]any{
		"accept": accept,
		"note":   note,
	}, nil, &reviewed)
	if status != http.StatusOK {
		h.t.Fatalf("review result: unexpected status %d", status)
	}
	return reviewed
}

// newSlot creates an extra retention slot directly through the repository, which
// keeps capacity edge cases independent of the seeded cabinet.
func (h *harness) newSlot(code string, temperature, capacity int) retention.Slot {
	h.t.Helper()
	lab, err := h.store().Identity().LaboratoryByCode(context.Background(), app.DefaultLaboratoryCode)
	if err != nil {
		h.t.Fatalf("load laboratory: %v", err)
	}
	slot, err := h.store().Retention().CreateSlot(context.Background(), retention.Slot{
		LaboratoryID: lab.ID,
		Code:         code,
		Zone:         "test",
		TemperatureC: temperature,
		Capacity:     capacity,
		Status:       retention.SlotAvailable,
		Version:      1,
		UpdatedAt:    h.clock.Now(),
	})
	if err != nil {
		h.t.Fatalf("create slot %s: %v", code, err)
	}
	return slot
}

// laboratoryID returns the seeded laboratory identifier.
func (h *harness) laboratoryID() int64 {
	h.t.Helper()
	lab, err := h.store().Identity().LaboratoryByCode(context.Background(), app.DefaultLaboratoryCode)
	if err != nil {
		h.t.Fatalf("load laboratory: %v", err)
	}
	return lab.ID
}

// runNotifier drives one notification sweep.
func (h *harness) runNotifier() int {
	h.t.Helper()
	processed, err := h.app.Notifier.RunOnce(context.Background())
	if err != nil {
		h.t.Fatalf("notifier sweep: %v", err)
	}
	return processed
}

// runSweeper drives one turnaround sweep.
func (h *harness) runSweeper() int {
	h.t.Helper()
	queued, err := h.app.Sweeper.RunOnce(context.Background())
	if err != nil {
		h.t.Fatalf("turnaround sweep: %v", err)
	}
	return queued
}

// permanentFailure builds a delivery error that must not be retried.
func permanentFailure(reason string) error {
	return worker.Permanent(reason)
}

func requestPath(id int64, suffix string) string {
	base := "/v1/assay-requests/" + itoa(id)
	if suffix == "" {
		return base
	}
	return base + "/" + suffix
}

func assignmentPath(id int64, suffix string) string {
	base := "/v1/test-assignments/" + itoa(id)
	if suffix == "" {
		return base
	}
	return base + "/" + suffix
}

func itoa(value int64) string {
	if value == 0 {
		return "0"
	}
	digits := make([]byte, 0, 20)
	for value > 0 {
		digits = append(digits, byte('0'+value%10))
		value /= 10
	}
	for left, right := 0, len(digits)-1; left < right; left, right = left+1, right-1 {
		digits[left], digits[right] = digits[right], digits[left]
	}
	return string(digits)
}
