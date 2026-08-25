-- Initial schema for the food assay control platform.
-- All timestamps are stored as RFC3339 strings in the +08:00 business zone.

CREATE TABLE laboratories (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    code          TEXT    NOT NULL UNIQUE,
    name          TEXT    NOT NULL,
    accredited_to TEXT    NOT NULL DEFAULT '',
    active        INTEGER NOT NULL DEFAULT 1,
    created_at    TEXT    NOT NULL
);

CREATE TABLE users (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    laboratory_id      INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    username           TEXT    NOT NULL,
    display_name       TEXT    NOT NULL,
    role               TEXT    NOT NULL,
    password_hash      TEXT    NOT NULL,
    active             INTEGER NOT NULL DEFAULT 1,
    session_generation INTEGER NOT NULL DEFAULT 1,
    created_at         TEXT    NOT NULL,
    updated_at         TEXT    NOT NULL,
    UNIQUE (laboratory_id, username)
);

CREATE TABLE sessions (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    user_id       INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    laboratory_id INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    token_digest  TEXT    NOT NULL UNIQUE,
    generation    INTEGER NOT NULL,
    issued_at     TEXT    NOT NULL,
    expires_at    TEXT    NOT NULL,
    last_seen_at  TEXT    NOT NULL,
    revoked_at    TEXT
);

CREATE INDEX idx_sessions_user ON sessions(user_id, expires_at);

CREATE TABLE clients (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    laboratory_id INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    code          TEXT    NOT NULL,
    name          TEXT    NOT NULL,
    contact_name  TEXT    NOT NULL DEFAULT '',
    contact_phone TEXT    NOT NULL DEFAULT '',
    created_at    TEXT    NOT NULL,
    UNIQUE (laboratory_id, code)
);

CREATE TABLE retention_slots (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    laboratory_id   INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    code            TEXT    NOT NULL,
    zone            TEXT    NOT NULL,
    temperature_c   INTEGER NOT NULL,
    capacity        INTEGER NOT NULL CHECK (capacity > 0),
    used_count      INTEGER NOT NULL DEFAULT 0 CHECK (used_count >= 0),
    status          TEXT    NOT NULL,
    version         INTEGER NOT NULL DEFAULT 1,
    updated_at      TEXT    NOT NULL,
    last_release_at TEXT,
    UNIQUE (laboratory_id, code),
    CHECK (used_count <= capacity)
);

CREATE TABLE test_methods (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    code             TEXT    NOT NULL UNIQUE,
    name             TEXT    NOT NULL,
    matrix           TEXT    NOT NULL,
    analyte          TEXT    NOT NULL,
    limit_value      REAL    NOT NULL CHECK (limit_value > 0),
    unit             TEXT    NOT NULL,
    turnaround_hours INTEGER NOT NULL CHECK (turnaround_hours > 0),
    active           INTEGER NOT NULL DEFAULT 1,
    created_at       TEXT    NOT NULL
);

CREATE TABLE instruments (
    id                   INTEGER PRIMARY KEY AUTOINCREMENT,
    laboratory_id        INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    code                 TEXT    NOT NULL,
    model                TEXT    NOT NULL,
    status               TEXT    NOT NULL,
    calibration_due_at   TEXT    NOT NULL,
    active_assignment_id INTEGER,
    version              INTEGER NOT NULL DEFAULT 1,
    updated_at           TEXT    NOT NULL,
    UNIQUE (laboratory_id, code)
);

CREATE UNIQUE INDEX idx_instruments_active_assignment
    ON instruments(active_assignment_id)
    WHERE active_assignment_id IS NOT NULL;

CREATE TABLE assay_requests (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    laboratory_id INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    client_id     INTEGER NOT NULL REFERENCES clients(id) ON DELETE RESTRICT,
    code          TEXT    NOT NULL,
    product_name  TEXT    NOT NULL,
    food_category TEXT    NOT NULL,
    batch_no      TEXT    NOT NULL DEFAULT '',
    priority      TEXT    NOT NULL,
    status        TEXT    NOT NULL,
    version       INTEGER NOT NULL DEFAULT 1,
    received_at   TEXT    NOT NULL,
    due_at        TEXT    NOT NULL,
    report_no     TEXT    NOT NULL DEFAULT '',
    created_at    TEXT    NOT NULL,
    updated_at    TEXT    NOT NULL,
    closed_at     TEXT,
    UNIQUE (laboratory_id, code)
);

CREATE INDEX idx_requests_status ON assay_requests(laboratory_id, status, received_at);
CREATE INDEX idx_requests_due ON assay_requests(laboratory_id, due_at);

CREATE TABLE sample_units (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    request_id    INTEGER NOT NULL REFERENCES assay_requests(id) ON DELETE CASCADE,
    laboratory_id INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    code          TEXT    NOT NULL,
    description   TEXT    NOT NULL,
    mass_grams    INTEGER NOT NULL CHECK (mass_grams > 0),
    status        TEXT    NOT NULL,
    slot_id       INTEGER REFERENCES retention_slots(id) ON DELETE RESTRICT,
    stored_at     TEXT,
    released_at   TEXT,
    created_at    TEXT    NOT NULL,
    updated_at    TEXT    NOT NULL,
    UNIQUE (laboratory_id, code)
);

CREATE INDEX idx_sample_units_request ON sample_units(request_id, status);

CREATE TABLE test_assignments (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    laboratory_id  INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    request_id     INTEGER NOT NULL REFERENCES assay_requests(id) ON DELETE CASCADE,
    sample_unit_id INTEGER NOT NULL REFERENCES sample_units(id) ON DELETE CASCADE,
    method_id      INTEGER NOT NULL REFERENCES test_methods(id) ON DELETE RESTRICT,
    analyst_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    instrument_id  INTEGER NOT NULL REFERENCES instruments(id) ON DELETE RESTRICT,
    status         TEXT    NOT NULL,
    attempt        INTEGER NOT NULL DEFAULT 1,
    version        INTEGER NOT NULL DEFAULT 1,
    scheduled_at   TEXT    NOT NULL,
    due_at         TEXT    NOT NULL,
    started_at     TEXT,
    measured_at    TEXT,
    reviewed_at    TEXT,
    updated_at     TEXT    NOT NULL,
    UNIQUE (sample_unit_id, method_id)
);

CREATE INDEX idx_assignments_request ON test_assignments(request_id, status);
CREATE INDEX idx_assignments_instrument ON test_assignments(instrument_id, status);

CREATE TABLE assay_results (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    assignment_id  INTEGER NOT NULL REFERENCES test_assignments(id) ON DELETE CASCADE,
    attempt        INTEGER NOT NULL,
    measured_value REAL    NOT NULL CHECK (measured_value >= 0),
    unit           TEXT    NOT NULL,
    verdict        TEXT    NOT NULL,
    control_passed INTEGER NOT NULL DEFAULT 1,
    remark         TEXT    NOT NULL DEFAULT '',
    recorded_by    INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    recorded_at    TEXT    NOT NULL,
    reviewed_by    INTEGER REFERENCES users(id) ON DELETE RESTRICT,
    reviewed_at    TEXT,
    review_note    TEXT    NOT NULL DEFAULT '',
    UNIQUE (assignment_id, attempt)
);

CREATE TABLE retest_orders (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    laboratory_id INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    request_id    INTEGER NOT NULL REFERENCES assay_requests(id) ON DELETE CASCADE,
    assignment_id INTEGER NOT NULL REFERENCES test_assignments(id) ON DELETE CASCADE,
    reason        TEXT    NOT NULL,
    status        TEXT    NOT NULL,
    opened_by     INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    opened_at     TEXT    NOT NULL,
    resolved_by   INTEGER REFERENCES users(id) ON DELETE RESTRICT,
    resolved_at   TEXT,
    resolution    TEXT    NOT NULL DEFAULT ''
);

CREATE INDEX idx_retest_request ON retest_orders(request_id, status);

CREATE TABLE dispositions (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    laboratory_id   INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    request_id      INTEGER NOT NULL UNIQUE REFERENCES assay_requests(id) ON DELETE CASCADE,
    report_no       TEXT    NOT NULL UNIQUE,
    decision        TEXT    NOT NULL,
    summary         TEXT    NOT NULL DEFAULT '',
    total_assays    INTEGER NOT NULL CHECK (total_assays > 0),
    failed_assays   INTEGER NOT NULL DEFAULT 0 CHECK (failed_assays >= 0),
    issued_by       INTEGER NOT NULL REFERENCES users(id) ON DELETE RESTRICT,
    issued_at       TEXT    NOT NULL,
    notified_client INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE audit_events (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    laboratory_id INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    actor_id      INTEGER NOT NULL DEFAULT 0,
    actor_role    TEXT    NOT NULL DEFAULT '',
    action        TEXT    NOT NULL,
    object_type   TEXT    NOT NULL,
    object_id     TEXT    NOT NULL DEFAULT '',
    outcome       TEXT    NOT NULL,
    request_id    TEXT    NOT NULL DEFAULT '',
    detail        TEXT    NOT NULL DEFAULT '{}',
    occurred_at   TEXT    NOT NULL
);

CREATE INDEX idx_audit_object ON audit_events(laboratory_id, object_type, object_id);
CREATE INDEX idx_audit_action ON audit_events(laboratory_id, action, occurred_at);

CREATE TABLE notification_jobs (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    laboratory_id    INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    kind             TEXT    NOT NULL,
    payload          TEXT    NOT NULL,
    status           TEXT    NOT NULL,
    attempts         INTEGER NOT NULL DEFAULT 0,
    max_attempts     INTEGER NOT NULL,
    next_run_at      TEXT    NOT NULL,
    lease_owner      TEXT    NOT NULL DEFAULT '',
    lease_expires_at TEXT,
    last_error       TEXT    NOT NULL DEFAULT '',
    created_at       TEXT    NOT NULL,
    updated_at       TEXT    NOT NULL
);

CREATE INDEX idx_jobs_ready ON notification_jobs(status, next_run_at);

CREATE TABLE idempotency_records (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    laboratory_id INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    method        TEXT    NOT NULL,
    path          TEXT    NOT NULL,
    key           TEXT    NOT NULL,
    fingerprint   TEXT    NOT NULL,
    status        TEXT    NOT NULL,
    response_body TEXT    NOT NULL DEFAULT '',
    created_at    TEXT    NOT NULL,
    completed_at  TEXT,
    UNIQUE (laboratory_id, method, path, key)
);

CREATE TABLE business_sequences (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    laboratory_id INTEGER NOT NULL REFERENCES laboratories(id) ON DELETE RESTRICT,
    name          TEXT    NOT NULL,
    current_value INTEGER NOT NULL DEFAULT 0,
    updated_at    TEXT    NOT NULL,
    UNIQUE (laboratory_id, name)
);
