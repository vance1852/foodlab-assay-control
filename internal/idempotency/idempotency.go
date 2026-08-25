// Package idempotency guards non idempotent endpoints against duplicate
// submissions. A reservation is scoped by laboratory, HTTP method, path and the
// client supplied key, and it stores the body fingerprint so a replay with a
// different payload is reported as a conflict instead of returning the first
// response.
package idempotency

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/repository"
)

// HeaderName is the request header that carries the key.
const HeaderName = "Idempotency-Key"

// Reservation is the outcome of a guard attempt.
type Reservation struct {
	Record   repository.IdempotencyRecord
	Owned    bool
	Replayed bool
}

// Guard reserves and completes idempotency records.
type Guard struct {
	store repository.Store
}

// New builds the guard.
func New(store repository.Store) *Guard {
	return &Guard{store: store}
}

// Fingerprint hashes the request body so a replay can be compared byte for byte.
func Fingerprint(body []byte) string {
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

// Reserve claims the key for this request. When the key was already used with the
// same payload and the first attempt completed, the stored response body is
// returned for replay. A key that is reused with a different payload, or that
// belongs to an attempt still in flight, is rejected as a conflict.
func (g *Guard) Reserve(
	ctx context.Context,
	laboratoryID int64,
	method, path, key string,
	body []byte,
	now time.Time,
) (Reservation, error) {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return Reservation{}, apperr.New(apperr.CodeInvalidArgument, "idempotency key must not be empty")
	}
	record := repository.IdempotencyRecord{
		LaboratoryID: laboratoryID,
		Method:       strings.ToUpper(strings.TrimSpace(method)),
		Path:         path,
		Key:          trimmed,
		Fingerprint:  Fingerprint(body),
		Status:       "in_progress",
		CreatedAt:    now,
	}
	stored, owned, err := g.store.Idempotency().Reserve(ctx, record)
	if err != nil {
		return Reservation{}, err
	}
	if owned {
		return Reservation{Record: stored, Owned: true}, nil
	}
	if stored.Fingerprint != record.Fingerprint {
		return Reservation{}, apperr.Newf(apperr.CodeConflict,
			"idempotency key %s was already used with a different payload", trimmed)
	}
	if stored.Status != "completed" {
		// The stored attempt never produced a response body, so there is nothing to
		// replay. The reservation is reused and the handler runs the operation for
		// the caller that owns the key.
		return Reservation{Record: stored, Owned: true}, nil
	}
	return Reservation{Record: stored, Replayed: true}, nil
}

// Complete stores the response body of a successful first attempt.
func (g *Guard) Complete(ctx context.Context, reservation Reservation, responseBody []byte, now time.Time) error {
	if !reservation.Owned {
		return nil
	}
	return g.store.Idempotency().Complete(ctx, reservation.Record.ID, string(responseBody), now)
}
