# foodlab-assay-control

Backend platform for a third party food testing laboratory. It covers the regulated
path a food sample takes through the laboratory: a client submits an inspection
request, the intake desk registers sample units into the legally mandated retention
cabinet, analysts schedule accredited assays on calibrated instruments, the quality
reviewer accepts or repeats each measurement, and finally the laboratory issues the
disposition report and archives the file.

The service is a pure Go backend. It uses SQLite through the pure Go
`modernc.org/sqlite` driver, so the binary cross-compiles to any target without a C
toolchain.

## Two interdependent business paths

1. **Intake chain** — sign in, create an inspection request, register sample units
   into a temperature-appropriate retention slot, accept the request for testing.
2. **Measurement chain** — schedule an assay (method plus instrument), record the
   measurement, review it, adjudicate any retest order, issue the report, close the
   file and release the retention positions.

The two chains depend on each other in both directions: nothing can be scheduled
before intake is accepted, and the request cannot be closed before the measurement
chain reaches a reviewed and reported state.

## Roles

| Role | Responsibilities |
| --- | --- |
| `intake_officer` | create requests, register sample units, accept requests |
| `lab_analyst` | schedule assays, record measurements |
| `quality_reviewer` | review measurements, adjudicate retests, issue reports, close files |

Authentication uses opaque bearer tokens backed by server side sessions. Only the
token digest is stored. Signing out revokes the session and advances an account
generation counter, which immediately fences every token issued earlier.

## Data model

| Table | Purpose |
| --- | --- |
| `laboratories` | testing sites; every business row is scoped to one site |
| `users` | staff accounts, roles and session generation |
| `sessions` | revocable server side sessions |
| `clients` | organisations submitting samples |
| `assay_requests` | inspection request lifecycle, priority and turnaround deadline |
| `sample_units` | physical portions, custody state and retention position |
| `retention_slots` | retention cabinet capacity, temperature and usage counter |
| `test_methods` | accredited methods with regulatory limits and turnaround |
| `instruments` | measuring devices, calibration window and exclusive binding |
| `test_assignments` | scheduled assays, attempts and deadlines |
| `assay_results` | measurements, verdicts, quality control and review state |
| `retest_orders` | out-of-limit or control failures awaiting adjudication |
| `dispositions` | issued reports and their decision |
| `audit_events` | actor, object, action, outcome and request correlation |
| `notification_jobs` | durable outbound notifications with leases and retries |
| `idempotency_records` | request fingerprints scoped by site, method, path and key |
| `business_sequences` | gap free request and report numbers |
| `schema_migrations` | applied migration ledger |

Migrations live in `migrations/*.sql` and are embedded into the binary. They are
applied in version order, each in its own transaction together with its ledger row.
A database that records a migration this binary does not know, or records a known
version under a different name, is rejected instead of being repaired silently.

## Invariants worth knowing

- Retention capacity is claimed with a conditional `UPDATE`, so parallel intake can
  never oversubscribe a slot.
- An instrument is exclusive: the binding is a conditional update guarded by the
  calibration window and by a unique index on the active assignment.
- `assay_requests` and `test_assignments` carry a `version` column and are updated
  optimistically; a stale writer is rejected with a conflict.
- Report issuance writes the disposition, advances the request, queues the client
  notification and appends the audit entry in one transaction.
- A pending retest order blocks report issuance.
- Notification jobs are leased; an expired lease is reclaimed, retries use
  exponential backoff, and an exhausted budget records a permanent failure plus an
  audit entry.
- Context cancellation propagates from HTTP through the services, the repositories
  and the workers.
- Deadlines use a fixed +08:00 business zone, so container images do not need tzdata.

## HTTP API

| Method and path | Purpose |
| --- | --- |
| `GET /healthz` | liveness |
| `GET /readyz` | readiness, verifies the database |
| `POST /v1/auth/login` | issue a bearer token |
| `POST /v1/auth/logout` | revoke the current session |
| `GET /v1/auth/session` | describe the caller and its capabilities |
| `POST /v1/assay-requests` | register an inspection request (honours `Idempotency-Key`) |
| `GET /v1/assay-requests` | list with `status`, `category`, `client_id`, `sort`, `order`, `page`, `page_size` |
| `GET /v1/assay-requests/{id}` | aggregated request view |
| `POST /v1/assay-requests/{id}/samples` | register a sample unit into a retention slot |
| `POST /v1/assay-requests/{id}/accept` | accept the request for testing |
| `POST /v1/assay-requests/{id}/report` | issue the disposition |
| `POST /v1/assay-requests/{id}/close` | archive and release retention positions |
| `POST /v1/assay-requests/{id}/retests/{retestID}/resolve` | adjudicate a retest order |
| `POST /v1/test-assignments` | schedule one assay |
| `POST /v1/test-assignments/batch` | schedule several assays, per item outcome |
| `POST /v1/test-assignments/{id}/result` | record a measurement |
| `POST /v1/test-assignments/{id}/review` | accept or reject a measurement |
| `GET /v1/instruments` | instrument fleet and calibration state |
| `GET /v1/retention-slots` | retention cabinet state |

Every failure uses one envelope with a stable code, an operator readable message and
the correlation identifier:

```json
{"error":{"code":"resource_exhausted","message":"retention slot CHL-01 has no free position (capacity 6)","request_id":"req_1a2b3c"}}
```

## Running locally

```bash
cp .env.example .env
go run ./cmd/server
```

On an empty database the process seeds one laboratory (`SHFA01`), three accounts,
four retention slots, six accredited methods and four instruments. Set
`FOODLAB_BOOTSTRAP_PASSWORD` to choose the seeded password; leaving it empty makes
the process generate one and log it once.

```bash
curl -s localhost:8080/healthz
curl -s -X POST localhost:8080/v1/auth/login \
  -H 'content-type: application/json' \
  -d '{"laboratory_code":"SHFA01","username":"intake.officer","password":"<seeded>"}'
```

## Verification

```bash
go build ./...
go vet ./...
go test ./... -count=1
go test -race ./... -count=1
```

## Container

```bash
docker build --platform linux/amd64 -t foodlab-assay-control:amd64 .
docker run --rm -p 8080:8080 foodlab-assay-control:amd64
```

The image also builds for `linux/arm64`. The build stage cross-compiles from the
host platform, the runtime stage is Alpine, and the container runs as an unprivileged
user with the database on a volume.
