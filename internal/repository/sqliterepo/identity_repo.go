package sqliterepo

import (
	"context"
	"database/sql"
	"time"

	"github.com/vance1852/foodlab-assay-control/internal/apperr"
	"github.com/vance1852/foodlab-assay-control/internal/domain/identity"
)

type identityRepo struct {
	q queryer
}

const laboratoryColumns = `id, code, name, accredited_to, active, created_at`

func (r identityRepo) CreateLaboratory(ctx context.Context, lab identity.Laboratory) (identity.Laboratory, error) {
	if err := lab.Validate(); err != nil {
		return identity.Laboratory{}, err
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO laboratories (code, name, accredited_to, active, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		lab.Code, lab.Name, lab.AccreditedTo, boolValue(lab.Active), timeText(lab.CreatedAt),
	)
	if err != nil {
		return identity.Laboratory{}, mapError(err, "laboratory")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return identity.Laboratory{}, mapError(err, "laboratory")
	}
	lab.ID = id
	return lab, nil
}

func (r identityRepo) LaboratoryByCode(ctx context.Context, code string) (identity.Laboratory, error) {
	row := r.q.QueryRowContext(ctx, `SELECT `+laboratoryColumns+` FROM laboratories WHERE code = ?`, code)
	return scanLaboratory(row)
}

func (r identityRepo) LaboratoryByID(ctx context.Context, id int64) (identity.Laboratory, error) {
	row := r.q.QueryRowContext(ctx, `SELECT `+laboratoryColumns+` FROM laboratories WHERE id = ?`, id)
	return scanLaboratory(row)
}

// ListLaboratories returns the active sites. Background workers iterate over this
// list, so inactive sites are filtered out at the source.
func (r identityRepo) ListLaboratories(ctx context.Context) ([]identity.Laboratory, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT `+laboratoryColumns+` FROM laboratories WHERE active = 1 ORDER BY code ASC`)
	if err != nil {
		return nil, mapError(err, "laboratory list")
	}
	defer rows.Close()

	laboratories := make([]identity.Laboratory, 0, 4)
	for rows.Next() {
		var (
			lab       identity.Laboratory
			active    int64
			createdAt string
		)
		if err := rows.Scan(&lab.ID, &lab.Code, &lab.Name, &lab.AccreditedTo, &active, &createdAt); err != nil {
			return nil, mapError(err, "laboratory list")
		}
		created, err := parseTime(createdAt, "laboratory")
		if err != nil {
			return nil, err
		}
		lab.Active = active != 0
		lab.CreatedAt = created
		laboratories = append(laboratories, lab)
	}
	if err := rows.Err(); err != nil {
		return nil, mapError(err, "laboratory list")
	}
	return laboratories, nil
}

const userColumns = `id, laboratory_id, username, display_name, role, password_hash, active, created_at, updated_at`

func (r identityRepo) CreateUser(ctx context.Context, user identity.User) (identity.User, error) {
	if err := user.Validate(); err != nil {
		return identity.User{}, err
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO users (laboratory_id, username, display_name, role, password_hash, active, session_generation, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)`,
		user.LaboratoryID, user.Username, user.DisplayName, string(user.Role), user.PasswordHash,
		boolValue(user.Active), timeText(user.CreatedAt), timeText(user.UpdatedAt),
	)
	if err != nil {
		return identity.User{}, mapError(err, "user account")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return identity.User{}, mapError(err, "user account")
	}
	user.ID = id
	return user, nil
}

func (r identityRepo) UserByUsername(ctx context.Context, laboratoryCode, username string) (identity.User, error) {
	row := r.q.QueryRowContext(ctx, `
		SELECT u.id, u.laboratory_id, u.username, u.display_name, u.role, u.password_hash, u.active, u.created_at, u.updated_at
		FROM users u
		JOIN laboratories l ON l.id = u.laboratory_id
		WHERE l.code = ? AND u.username = ?`,
		laboratoryCode, username,
	)
	return scanUser(row)
}

func (r identityRepo) UserByID(ctx context.Context, id int64) (identity.User, error) {
	row := r.q.QueryRowContext(ctx, `SELECT `+userColumns+` FROM users WHERE id = ?`, id)
	return scanUser(row)
}

func (r identityRepo) SessionGeneration(ctx context.Context, userID int64) (int64, error) {
	var generation int64
	err := r.q.QueryRowContext(ctx, `SELECT session_generation FROM users WHERE id = ?`, userID).Scan(&generation)
	if err != nil {
		return 0, mapError(err, "user account")
	}
	return generation, nil
}

func (r identityRepo) BumpSessionGeneration(ctx context.Context, userID int64) (int64, error) {
	result, err := r.q.ExecContext(ctx,
		`UPDATE users SET session_generation = session_generation + 1 WHERE id = ?`, userID)
	if err != nil {
		return 0, mapError(err, "user account")
	}
	count, err := affectedRows(result, "user account")
	if err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, apperr.New(apperr.CodeNotFound, "user account was not found")
	}
	return r.SessionGeneration(ctx, userID)
}

const sessionColumns = `id, user_id, laboratory_id, token_digest, generation, issued_at, expires_at, last_seen_at, revoked_at`

func (r identityRepo) CreateSession(ctx context.Context, session identity.Session) (identity.Session, error) {
	if err := session.Validate(); err != nil {
		return identity.Session{}, err
	}
	result, err := r.q.ExecContext(ctx, `
		INSERT INTO sessions (user_id, laboratory_id, token_digest, generation, issued_at, expires_at, last_seen_at, revoked_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		session.UserID, session.LaboratoryID, session.TokenDigest, session.Generation,
		timeText(session.IssuedAt), timeText(session.ExpiresAt), timeText(session.LastSeenAt),
		nullTimeText(session.RevokedAt),
	)
	if err != nil {
		return identity.Session{}, mapError(err, "session")
	}
	id, err := result.LastInsertId()
	if err != nil {
		return identity.Session{}, mapError(err, "session")
	}
	session.ID = id
	return session, nil
}

func (r identityRepo) SessionByDigest(ctx context.Context, digest string) (identity.Session, error) {
	row := r.q.QueryRowContext(ctx, `SELECT `+sessionColumns+` FROM sessions WHERE token_digest = ?`, digest)
	return scanSession(row)
}

func (r identityRepo) TouchSession(ctx context.Context, sessionID int64, at time.Time) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE sessions SET last_seen_at = ? WHERE id = ? AND revoked_at IS NULL`,
		timeText(at), sessionID)
	if err != nil {
		return mapError(err, "session")
	}
	return nil
}

func (r identityRepo) RevokeSession(ctx context.Context, sessionID int64, at time.Time) error {
	result, err := r.q.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`,
		timeText(at), sessionID)
	if err != nil {
		return mapError(err, "session")
	}
	count, err := affectedRows(result, "session")
	if err != nil {
		return err
	}
	if count == 0 {
		return apperr.New(apperr.CodeFailedPrecondition, "session is already revoked")
	}
	return nil
}

func (r identityRepo) RevokeUserSessions(ctx context.Context, userID int64, at time.Time) (int64, error) {
	result, err := r.q.ExecContext(ctx,
		`UPDATE sessions SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL`,
		timeText(at), userID)
	if err != nil {
		return 0, mapError(err, "session")
	}
	return affectedRows(result, "session")
}

func scanLaboratory(row *sql.Row) (identity.Laboratory, error) {
	var (
		lab       identity.Laboratory
		active    int64
		createdAt string
	)
	if err := row.Scan(&lab.ID, &lab.Code, &lab.Name, &lab.AccreditedTo, &active, &createdAt); err != nil {
		return identity.Laboratory{}, mapError(err, "laboratory")
	}
	parsed, err := parseTime(createdAt, "laboratory")
	if err != nil {
		return identity.Laboratory{}, err
	}
	lab.Active = active != 0
	lab.CreatedAt = parsed
	return lab, nil
}

func scanUser(row *sql.Row) (identity.User, error) {
	var (
		user      identity.User
		role      string
		active    int64
		createdAt string
		updatedAt string
	)
	err := row.Scan(&user.ID, &user.LaboratoryID, &user.Username, &user.DisplayName, &role,
		&user.PasswordHash, &active, &createdAt, &updatedAt)
	if err != nil {
		return identity.User{}, mapError(err, "user account")
	}
	created, err := parseTime(createdAt, "user account")
	if err != nil {
		return identity.User{}, err
	}
	updated, err := parseTime(updatedAt, "user account")
	if err != nil {
		return identity.User{}, err
	}
	user.Role = identity.Role(role)
	user.Active = active != 0
	user.CreatedAt = created
	user.UpdatedAt = updated
	return user, nil
}

func scanSession(row *sql.Row) (identity.Session, error) {
	var (
		session    identity.Session
		issuedAt   string
		expiresAt  string
		lastSeenAt string
		revokedAt  sql.NullString
	)
	err := row.Scan(&session.ID, &session.UserID, &session.LaboratoryID, &session.TokenDigest,
		&session.Generation, &issuedAt, &expiresAt, &lastSeenAt, &revokedAt)
	if err != nil {
		return identity.Session{}, mapError(err, "session")
	}
	issued, err := parseTime(issuedAt, "session")
	if err != nil {
		return identity.Session{}, err
	}
	expires, err := parseTime(expiresAt, "session")
	if err != nil {
		return identity.Session{}, err
	}
	lastSeen, err := parseTime(lastSeenAt, "session")
	if err != nil {
		return identity.Session{}, err
	}
	revoked, err := parseNullTime(revokedAt, "session")
	if err != nil {
		return identity.Session{}, err
	}
	session.IssuedAt = issued
	session.ExpiresAt = expires
	session.LastSeenAt = lastSeen
	session.RevokedAt = revoked
	return session, nil
}

func boolValue(value bool) int64 {
	if value {
		return 1
	}
	return 0
}
