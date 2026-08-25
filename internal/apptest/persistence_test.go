package apptest

import (
	"context"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/assay"
	"github.com/vance1852/foodlab-assay-control/internal/storage/sqlitedb"
	"github.com/vance1852/foodlab-assay-control/migrations"
)

func TestMigrationsAreOrderedAndComplete(t *testing.T) {
	steps, err := migrations.All()
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	if len(steps) < 2 {
		t.Fatalf("expected at least two migrations, got %d", len(steps))
	}
	for i := 1; i < len(steps); i++ {
		if steps[i-1].Version >= steps[i].Version {
			t.Fatalf("migrations must be ordered: %d before %d", steps[i-1].Version, steps[i].Version)
		}
	}
	if steps[0].Name == "" || steps[0].SQL == "" {
		t.Fatal("the first migration must carry a name and a body")
	}
}

func TestRepeatedStartupKeepsSchemaAndData(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "restart.sqlite")

	first := newHarnessAt(t, dbPath)
	intake := first.login("intake.officer")
	created := first.createRequest(intake, "CL-5001", "dairy", "expedite")
	first.registerSample(intake, created.ID, "CHL-01", 260)
	accepted := first.acceptRequest(intake, created.ID)
	if err := first.app.Close(); err != nil {
		t.Fatalf("close the first application: %v", err)
	}

	second := newHarnessAt(t, dbPath)
	reopened, err := second.store().Requests().RequestByID(context.Background(), second.laboratoryID(), created.ID)
	if err != nil {
		t.Fatalf("read the request after restart: %v", err)
	}
	if reopened.Status != assay.StatusAccepted {
		t.Fatalf("expected the accepted state to survive the restart, got %q", reopened.Status)
	}
	if reopened.Version != accepted.Version {
		t.Fatalf("expected version %d after the restart, got %d", accepted.Version, reopened.Version)
	}
	if reopened.Code != created.Code {
		t.Fatalf("expected the request code to be stable, got %q", reopened.Code)
	}

	units, err := second.store().Samples().SampleUnitsByRequest(context.Background(), second.laboratoryID(), created.ID)
	if err != nil {
		t.Fatalf("read sample units after restart: %v", err)
	}
	if len(units) != 1 || units[0].SlotID == nil {
		t.Fatalf("expected the stored unit and its slot to survive the restart, got %+v", units)
	}
	slot, err := second.store().Retention().SlotByCode(context.Background(), second.laboratoryID(), "CHL-01")
	if err != nil {
		t.Fatalf("read slot after restart: %v", err)
	}
	if slot.UsedCount != 1 {
		t.Fatalf("expected the occupied retention position to survive the restart, got %d", slot.UsedCount)
	}

	// The bootstrap must not duplicate reference data on the second start.
	instruments, err := second.store().Analysis().ListInstruments(context.Background(), second.laboratoryID())
	if err != nil {
		t.Fatalf("read instruments after restart: %v", err)
	}
	if len(instruments) != 4 {
		t.Fatalf("expected the four seeded instruments, got %d", len(instruments))
	}
	slots, err := second.store().Retention().ListSlots(context.Background(), second.laboratoryID())
	if err != nil {
		t.Fatalf("read slots after restart: %v", err)
	}
	if len(slots) != 4 {
		t.Fatalf("expected the four seeded retention slots, got %d", len(slots))
	}

	// The workflow continues on the reopened database.
	analyst := second.login("lab.analyst")
	scheduled := second.schedule(analyst, created.ID, units[0].ID, "GB5009-268-DAIRY-PB", "ICP-01")
	if scheduled.Assignment.ID == 0 {
		t.Fatal("expected scheduling to work after the restart")
	}
}

func TestMigrationLedgerDetectsUnknownVersion(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "ledger.sqlite")

	db, err := sqlitedb.Open(ctx, sqlitedb.Options{Path: dbPath})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	state, err := sqlitedb.Migrate(ctx, db)
	if err != nil {
		t.Fatalf("first migration: %v", err)
	}
	if len(state.AppliedNow) == 0 {
		t.Fatal("expected the first run to apply migrations")
	}

	replay, err := sqlitedb.Migrate(ctx, db)
	if err != nil {
		t.Fatalf("second migration: %v", err)
	}
	if len(replay.AppliedNow) != 0 {
		t.Fatalf("a replay must not apply migrations again, got %v", replay.AppliedNow)
	}
	if replay.CurrentVersion != state.CurrentVersion {
		t.Fatalf("expected a stable schema version, got %d then %d", state.CurrentVersion, replay.CurrentVersion)
	}

	if _, err := db.SQL().ExecContext(ctx,
		`INSERT INTO schema_migrations (version, name, applied_at) VALUES (9901, 'from_the_future', '2026-08-25T09:00:00+08:00')`,
	); err != nil {
		t.Fatalf("insert a foreign ledger row: %v", err)
	}
	if _, err := sqlitedb.Migrate(ctx, db); err == nil {
		t.Fatal("a database newer than the binary must be rejected")
	} else if apperr.CodeOf(err) != apperr.CodeConflict {
		t.Fatalf("expected a conflict, got %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
}

func TestMigrationLedgerDetectsRenamedVersion(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "renamed.sqlite")

	db, err := sqlitedb.Open(ctx, sqlitedb.Options{Path: dbPath})
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	if _, err := db.SQL().ExecContext(ctx, `
		CREATE TABLE schema_migrations (
			version INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			applied_at TEXT NOT NULL
		)`); err != nil {
		t.Fatalf("create ledger: %v", err)
	}
	if _, err := db.SQL().ExecContext(ctx,
		`INSERT INTO schema_migrations (version, name, applied_at) VALUES (1, 'handwritten', '2026-08-25T09:00:00+08:00')`,
	); err != nil {
		t.Fatalf("insert ledger row: %v", err)
	}

	if _, err := sqlitedb.Migrate(ctx, db); err == nil {
		t.Fatal("a recorded migration with a different name must be rejected")
	} else if apperr.CodeOf(err) != apperr.CodeConflict {
		t.Fatalf("expected a conflict, got %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close database: %v", err)
	}
}

func TestIntakeChannelColumnIsBackfilled(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")

	var created requestFixture
	if status := h.request(http.MethodPost, "/v1/assay-requests", intake, map[string]any{
		"client_code":   "CL-5002",
		"client_name":   "Nanhu Aquatic",
		"product_name":  "chilled sea bass",
		"food_category": "aquatic_product",
		"priority":      "routine",
	}, nil, &created); status != http.StatusCreated {
		t.Fatal("create request returned an unexpected status")
	}
	if created.IntakeChannel != string(assay.ChannelWalkIn) {
		t.Fatalf("a request without an explicit channel must default to walk-in, got %q", created.IntakeChannel)
	}

	stored, err := h.store().Requests().RequestByCode(context.Background(), h.laboratoryID(), created.Code)
	if err != nil {
		t.Fatalf("read request: %v", err)
	}
	if stored.IntakeChannel != assay.ChannelWalkIn {
		t.Fatalf("expected the persisted channel to be walk-in, got %q", stored.IntakeChannel)
	}
}

func TestRepositoryReturnsIndependentSlices(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	created := h.createRequest(intake, "CL-5003", "dairy", "routine")
	h.registerSample(intake, created.ID, "CHL-01", 200)
	h.registerSample(intake, created.ID, "CHL-02", 210)

	first, err := h.store().Samples().SampleUnitsByRequest(context.Background(), h.laboratoryID(), created.ID)
	if err != nil {
		t.Fatalf("read sample units: %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("expected two stored units, got %d", len(first))
	}
	first[0].Description = "mutated by the caller"
	first[0].MassGrams = 1

	second, err := h.store().Samples().SampleUnitsByRequest(context.Background(), h.laboratoryID(), created.ID)
	if err != nil {
		t.Fatalf("re-read sample units: %v", err)
	}
	if second[0].Description == "mutated by the caller" || second[0].MassGrams == 1 {
		t.Fatal("a caller must not be able to mutate persisted state through a returned slice")
	}
}

func TestAuditDetailIsNotAliasedByCaller(t *testing.T) {
	h := newHarness(t)
	intake := h.login("intake.officer")
	created := h.createRequest(intake, "CL-5004", "dairy", "routine")

	events, err := h.store().Audit().ListByObject(context.Background(), h.laboratoryID(), "assay_request", itoa(created.ID))
	if err != nil {
		t.Fatalf("read audit trail: %v", err)
	}
	if len(events) != 1 {
		t.Fatalf("expected one audit event, got %d", len(events))
	}
	events[0].Detail["code"] = "tampered"

	reloaded, err := h.store().Audit().ListByObject(context.Background(), h.laboratoryID(), "assay_request", itoa(created.ID))
	if err != nil {
		t.Fatalf("re-read audit trail: %v", err)
	}
	if reloaded[0].Detail["code"] == "tampered" {
		t.Fatal("the audit trail must not be mutable through a returned event")
	}
	if reloaded[0].Detail["code"] != created.Code {
		t.Fatalf("expected the audit detail to keep the request code, got %q", reloaded[0].Detail["code"])
	}
}
