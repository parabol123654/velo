package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

func (s *Store) HasUsers() (bool, error) {
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

func normalizeCredentials(email, name, password string) (string, string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	name = strings.TrimSpace(name)
	if email == "" || !strings.Contains(email, "@") {
		return "", "", fmt.Errorf("%w: valid email is required", ErrValidation)
	}
	if email == gitBotEmail {
		return "", "", fmt.Errorf("%w: %s is reserved for the GitHub user", ErrValidation, gitBotEmail)
	}
	if name == "" {
		return "", "", fmt.Errorf("%w: name is required", ErrValidation)
	}
	if err := validatePassword(password); err != nil {
		return "", "", err
	}
	return email, name, nil
}

func (s *Store) CreateFirstAdmin(email, name, password string) (*User, error) {
	email, name, err := normalizeCredentials(email, name, password)
	if err != nil {
		return nil, err
	}
	// Refuse before bcrypt, so setup on an installed server costs no CPU;
	// the transaction checks again for a setup racing this one.
	if has, err := s.HasUsers(); err != nil {
		return nil, err
	} else if has {
		return nil, fmt.Errorf("%w: initial admin already exists", ErrConflict)
	}
	hash, err := generateHash([]byte(password), passwordCost)
	if err != nil {
		return nil, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count); err != nil {
		return nil, err
	}
	if count > 0 {
		return nil, fmt.Errorf("%w: initial admin already exists", ErrConflict)
	}

	u := &User{
		ID:           newID(),
		Email:        email,
		Name:         name,
		Role:         "admin",
		PasswordHash: string(hash),
		CreatedAt:    nowUTC(),
	}
	_, err = tx.Exec(
		`INSERT INTO users (id, email, name, password_hash, role, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		u.ID, u.Email, u.Name, u.PasswordHash, u.Role, u.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return u, nil
}

func (s *Store) CreateUserDirect(email, name, password, role string) (*User, error) {
	email, name, err := normalizeCredentials(email, name, password)
	if err != nil {
		return nil, err
	}
	if role != "admin" && role != "member" {
		return nil, fmt.Errorf("%w: role must be admin or member", ErrValidation)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), passwordCost)
	if err != nil {
		return nil, err
	}
	u := &User{
		ID:           newID(),
		Email:        email,
		Name:         name,
		Role:         role,
		PasswordHash: string(hash),
		CreatedAt:    nowUTC(),
	}
	_, err = s.db.Exec(
		`INSERT INTO users (id, email, name, password_hash, role, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		u.ID, u.Email, u.Name, u.PasswordHash, u.Role, u.CreatedAt,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, fmt.Errorf("%w: email already registered", ErrConflict)
		}
		return nil, err
	}
	return u, nil
}

// compareHash is bcrypt's check; a variable so a test can count the calls.
var compareHash = bcrypt.CompareHashAndPassword

// generateHash is bcrypt's hash, a variable for the same reason.
var generateHash = bcrypt.GenerateFromPassword

// passwordCost is the bcrypt cost of new password hashes. It stays
// bcrypt.DefaultCost, the cost of dummyHash, except in tests that call
// SetPasswordCostForTests.
var passwordCost = bcrypt.DefaultCost

// SetPasswordCostForTests sets the bcrypt cost of new password hashes and
// returns a function that restores the previous cost. Test packages that
// create users call it with bcrypt.MinCost from TestMain, so they run fast
// (above all under -race); a test whose timing must match production calls
// it with bcrypt.DefaultCost. Velo itself never calls it.
func SetPasswordCostForTests(cost int) (restore func()) {
	prev := passwordCost
	passwordCost = cost
	return func() { passwordCost = prev }
}

// dummyHash is a bcrypt hash (DefaultCost) of a password no one has. Login
// checks against it when the email has no enabled account, so it takes as
// long as a wrong password and its timing does not reveal which emails exist.
var dummyHash = []byte("$2a$10$NQYjs6iVlUQvrUc0iUarz..HgEDEccsA3b7ACDSlEIR06veiPqM8a")

func (s *Store) AuthenticatePassword(email, password string) (*User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var u User
	err := s.db.QueryRow(
		`SELECT id, email, name, password_hash, role, created_at FROM users WHERE email = ? AND disabled_at IS NULL`,
		email,
	).Scan(&u.ID, &u.Email, &u.Name, &u.PasswordHash, &u.Role, &u.CreatedAt)
	if email == gitBotEmail { // the GitHub user never logs in, whatever its hash
		err = sql.ErrNoRows
	}
	if errors.Is(err, sql.ErrNoRows) {
		_ = compareHash(dummyHash, []byte(password))
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	// bcrypt reads only 72 bytes, so a longer password would match on its
	// prefix; no stored password is longer, so refuse it after the compare.
	if err := compareHash([]byte(u.PasswordHash), []byte(password)); err != nil || len(password) > maxPasswordBytes {
		return nil, ErrUnauthorized
	}
	return &u, nil
}

func (s *Store) CreateSession(userID string, ttl time.Duration) (string, time.Time, error) {
	raw := "vs_" + randomHex(24)
	now := nowUTC()
	exp := now.Add(ttl)
	_, err := s.db.Exec(
		`INSERT INTO sessions (token_hash, user_id, expires_at, created_at) VALUES (?, ?, ?, ?)`,
		hashToken(raw), userID, exp, now,
	)
	if err != nil {
		return "", time.Time{}, err
	}
	return raw, exp, nil
}

func (s *Store) GetUserBySession(rawToken string) (*User, error) {
	if rawToken == "" {
		return nil, ErrUnauthorized
	}
	var u User
	var exp time.Time
	err := s.db.QueryRow(
		`SELECT u.id, u.email, u.name, u.role, u.created_at, s.expires_at
		 FROM sessions s
		 JOIN users u ON u.id = s.user_id
		 WHERE s.token_hash = ? AND u.disabled_at IS NULL`,
		hashToken(rawToken),
	).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.CreatedAt, &exp)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if time.Now().UTC().After(exp) {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, hashToken(rawToken))
		return nil, ErrUnauthorized
	}
	return &u, nil
}

// DeleteExpiredSessions removes every expired session, which GetUserBySession
// otherwise only removes when one is presented. It returns how many went.
func (s *Store) DeleteExpiredSessions() (int64, error) {
	rows, err := s.db.Query(`SELECT token_hash, expires_at FROM sessions`)
	if err != nil {
		return 0, err
	}
	var expired []string
	now := time.Now().UTC()
	for rows.Next() {
		var hash string
		var exp time.Time
		if err := rows.Scan(&hash, &exp); err != nil {
			rows.Close()
			return 0, err
		}
		if now.After(exp) {
			expired = append(expired, hash)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	var n int64
	for _, hash := range expired {
		res, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, hash) // sessions are never extended
		if err != nil {
			return n, err
		}
		k, _ := res.RowsAffected()
		n += k
	}
	return n, nil
}

func (s *Store) DeleteSession(rawToken string) error {
	if rawToken == "" {
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, hashToken(rawToken))
	return err
}

func (s *Store) CreateAPIToken(userID, name string, scope TokenScope) (string, *APIToken, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		name = "CLI / MCP Token"
	}
	if scope.Access == "" {
		scope.Access = "write"
	}
	if scope.Access != "read" && scope.Access != "write" {
		return "", nil, fmt.Errorf("%w: access must be read or write", ErrValidation)
	}
	projectIDs := []string{}
	for _, ref := range scope.Projects {
		if strings.TrimSpace(ref) == "" {
			return "", nil, fmt.Errorf("%w: project ref cannot be empty", ErrValidation)
		}
		p, err := s.ResolveProject(ref)
		if err != nil {
			return "", nil, fmt.Errorf("%w: unknown project %q", ErrValidation, ref)
		}
		projectIDs = append(projectIDs, p.ID)
	}
	raw := "velo_" + randomHex(20)
	meta := &APIToken{
		ID:          newID(),
		UserID:      userID,
		Name:        name,
		TokenPrefix: raw[:12],
		Access:      scope.Access,
		ProjectIDs:  projectIDs,
		CreatedAt:   nowUTC(),
	}
	_, err := s.db.Exec(
		`INSERT INTO api_tokens (id, user_id, name, token_prefix, token_hash, access, project_ids, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		meta.ID, meta.UserID, meta.Name, meta.TokenPrefix, hashToken(raw), meta.Access, strings.Join(projectIDs, ","), meta.CreatedAt,
	)
	if err != nil {
		return "", nil, err
	}
	if err := s.fillProjectKeys([]*APIToken{meta}); err != nil {
		return "", nil, err
	}
	return raw, meta, nil
}

func splitIDs(csv string) []string {
	out := []string{}
	for _, id := range strings.Split(csv, ",") {
		if id != "" {
			out = append(out, id)
		}
	}
	return out
}

// fillProjectKeys sets ProjectKeys for display. A deleted project shows as
// "(deleted)" so a restricted token never looks unrestricted.
func (s *Store) fillProjectKeys(tokens []*APIToken) error {
	keys := map[string]string{}
	rows, err := s.db.Query(`SELECT id, key FROM projects`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, key string
		if err := rows.Scan(&id, &key); err != nil {
			return err
		}
		keys[id] = key
	}
	for _, t := range tokens {
		t.ProjectKeys = []string{}
		for _, id := range t.ProjectIDs {
			k, ok := keys[id]
			if !ok {
				k = "(deleted)"
			}
			t.ProjectKeys = append(t.ProjectKeys, k)
		}
	}
	return rows.Err()
}

// GetUserByAPIToken returns the token's user and the token itself, whose
// scope the caller must enforce.
func (s *Store) GetUserByAPIToken(rawToken string) (*User, *APIToken, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return nil, nil, ErrUnauthorized
	}
	h := hashToken(rawToken)
	var u User
	var t APIToken
	var projectIDs string
	err := s.db.QueryRow(
		`SELECT u.id, u.email, u.name, u.role, u.created_at, t.id, t.name, t.token_prefix, t.access, t.project_ids, t.created_at
		 FROM api_tokens t
		 JOIN users u ON u.id = t.user_id
		 WHERE t.token_hash = ? AND u.disabled_at IS NULL`,
		h,
	).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.CreatedAt, &t.ID, &t.Name, &t.TokenPrefix, &t.Access, &projectIDs, &t.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrUnauthorized
	}
	if err != nil {
		return nil, nil, err
	}
	t.UserID = u.ID
	t.ProjectIDs = splitIDs(projectIDs)
	// Bookkeeping, skipped while an import runs: the write would hold the
	// main connection, and every read behind it, for importBusyMS (gap 34).
	if !s.importing() {
		_, _ = s.db.Exec(`UPDATE api_tokens SET last_used_at = ? WHERE token_hash = ?`, nowUTC(), h)
	}
	return &u, &t, nil
}

func (s *Store) ListAPITokens(userID string) ([]APIToken, error) {
	rows, err := s.db.Query(
		`SELECT id, user_id, name, token_prefix, access, project_ids, created_at, last_used_at
		 FROM api_tokens WHERE user_id = ? ORDER BY created_at DESC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []APIToken{}
	for rows.Next() {
		var t APIToken
		var projectIDs string
		var lastUsed sql.NullTime
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &t.TokenPrefix, &t.Access, &projectIDs, &t.CreatedAt, &lastUsed); err != nil {
			return nil, err
		}
		t.ProjectIDs = splitIDs(projectIDs)
		if lastUsed.Valid {
			tm := lastUsed.Time
			t.LastUsedAt = &tm
		}
		out = append(out, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	ptrs := make([]*APIToken, len(out))
	for i := range out {
		ptrs[i] = &out[i]
	}
	return out, s.fillProjectKeys(ptrs)
}

func (s *Store) DeleteAPIToken(userID, tokenID string) error {
	res, err := s.db.Exec(`DELETE FROM api_tokens WHERE id = ? AND user_id = ?`, tokenID, userID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) CreateInvite(adminID, role string, ttl time.Duration) (*Invite, error) {
	if role == "" {
		role = "member"
	}
	if role != "admin" && role != "member" {
		return nil, fmt.Errorf("%w: invalid role", ErrValidation)
	}
	now := nowUTC()
	inv := &Invite{
		ID:        newID(),
		Code:      randomHex(12),
		Role:      role,
		CreatedBy: adminID,
		ExpiresAt: now.Add(ttl),
		CreatedAt: now,
	}
	_, err := s.db.Exec(
		`INSERT INTO invites (id, code, role, created_by, expires_at, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		inv.ID, inv.Code, inv.Role, inv.CreatedBy, inv.ExpiresAt, inv.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	return inv, nil
}

func (s *Store) ListInvites() ([]Invite, error) {
	rows, err := s.db.Query(
		`SELECT id, code, role, created_by, used_by, expires_at, created_at
		 FROM invites ORDER BY created_at DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []Invite{}
	for rows.Next() {
		var inv Invite
		var usedBy sql.NullString
		if err := rows.Scan(&inv.ID, &inv.Code, &inv.Role, &inv.CreatedBy, &usedBy, &inv.ExpiresAt, &inv.CreatedAt); err != nil {
			return nil, err
		}
		if usedBy.Valid {
			v := usedBy.String
			inv.UsedBy = &v
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

// usableInvite returns the invite with this code: ErrNotFound if there is
// none, ErrValidation if it expired or was used.
func usableInvite(q rowQuerier, code string) (*Invite, error) {
	var inv Invite
	var usedBy sql.NullString
	err := q.QueryRow(
		`SELECT id, role, used_by, expires_at FROM invites WHERE code = ?`,
		strings.TrimSpace(code),
	).Scan(&inv.ID, &inv.Role, &usedBy, &inv.ExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if usedBy.Valid || time.Now().UTC().After(inv.ExpiresAt) {
		return nil, fmt.Errorf("%w: invite expired or already used", ErrValidation)
	}
	return &inv, nil
}

func (s *Store) AcceptInvite(code, email, name, password string) (*User, error) {
	email, name, err := normalizeCredentials(email, name, password)
	if err != nil {
		return nil, err
	}
	// Check the code before bcrypt, so a bad one costs no CPU; check it again
	// in the transaction, since another request may have used it meanwhile.
	if _, err := usableInvite(s.db, code); err != nil {
		return nil, err
	}
	// The same for a taken email, which would otherwise hash on every retry
	// of a valid code; the unique index still catches a race.
	var taken int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE email = ?`, email).Scan(&taken); err != nil {
		return nil, err
	}
	if taken > 0 {
		return nil, fmt.Errorf("%w: email already registered", ErrConflict)
	}
	hash, err := generateHash([]byte(password), passwordCost)
	if err != nil {
		return nil, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	inv, err := usableInvite(tx, code)
	if err != nil {
		return nil, err
	}

	u := &User{
		ID:           newID(),
		Email:        email,
		Name:         name,
		Role:         inv.Role,
		PasswordHash: string(hash),
		CreatedAt:    nowUTC(),
	}
	_, err = tx.Exec(
		`INSERT INTO users (id, email, name, password_hash, role, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		u.ID, u.Email, u.Name, u.PasswordHash, u.Role, u.CreatedAt,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, fmt.Errorf("%w: email already registered", ErrConflict)
		}
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE invites SET used_by = ? WHERE id = ?`, u.ID, inv.ID); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return u, nil
}

func (s *Store) ListUsers() ([]User, error) {
	rows, err := s.db.Query(`SELECT id, email, name, role, disabled_at, created_at FROM users ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []User{}
	for rows.Next() {
		var u User
		var disabled sql.NullTime
		if err := rows.Scan(&u.ID, &u.Email, &u.Name, &u.Role, &disabled, &u.CreatedAt); err != nil {
			return nil, err
		}
		if disabled.Valid {
			tm := disabled.Time
			u.DisabledAt = &tm
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) getUser(id string) (*User, error) {
	var u User
	var disabled sql.NullTime
	err := s.db.QueryRow(
		`SELECT id, email, name, role, password_hash, disabled_at, created_at FROM users WHERE id = ?`, id,
	).Scan(&u.ID, &u.Email, &u.Name, &u.Role, &u.PasswordHash, &disabled, &u.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if disabled.Valid {
		tm := disabled.Time
		u.DisabledAt = &tm
	}
	return &u, nil
}

// maxPasswordBytes is bcrypt's limit: it reads no more.
const maxPasswordBytes = 72

func validatePassword(password string) error {
	if utf8.RuneCountInString(password) < 6 {
		return fmt.Errorf("%w: password must be at least 6 characters", ErrValidation)
	}
	if len(password) > maxPasswordBytes {
		return fmt.Errorf("%w: password must be at most 72 bytes", ErrValidation)
	}
	return nil
}

// ChangePassword lets a user change their own password. All of the user's
// sessions except keepSession (the caller's current one, may be empty) are revoked.
func (s *Store) ChangePassword(userID, current, next, keepSession string) error {
	u, err := s.getUser(userID)
	if err != nil {
		return err
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(current)) != nil || len(current) > maxPasswordBytes {
		return fmt.Errorf("%w: current password is incorrect", ErrValidation)
	}
	return s.setPassword(userID, next, keepSession)
}

// ResetPassword is the admin path: set a new password and revoke all sessions.
func (s *Store) ResetPassword(userID, next string) error {
	u, err := s.getUser(userID)
	if err != nil {
		return err
	}
	if u.Email == gitBotEmail {
		return fmt.Errorf("%w: the GitHub user cannot log in", ErrValidation)
	}
	return s.setPassword(userID, next, "")
}

func (s *Store) setPassword(userID, next, keepSession string) error {
	if err := validatePassword(next); err != nil {
		return err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(next), passwordCost)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE users SET password_hash = ? WHERE id = ?`, string(hash), userID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ? AND token_hash != ?`, userID, hashToken(keepSession)); err != nil {
		return err
	}
	return tx.Commit()
}

// keepsAnAdmin fails a transaction that left no enabled admin. It runs after
// the change, in the same transaction, so two concurrent removals cannot both
// pass (the store has one connection: a transaction holds off every other).
func keepsAnAdmin(tx querier) error {
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE role = 'admin' AND disabled_at IS NULL`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: cannot remove the last active admin", ErrValidation)
	}
	return nil
}

type UpdateUserInput struct {
	Role     *string `json:"role"`
	Disabled *bool   `json:"disabled"`
}

// UpdateUser changes a user's role or disabled flag (admin only). An admin
// cannot change themselves, and the last enabled admin cannot be demoted or disabled.
// Disabling revokes the user's sessions; API tokens stop working while disabled.
func (s *Store) UpdateUser(actorID, userID string, in UpdateUserInput) (*User, error) {
	if actorID == userID {
		return nil, fmt.Errorf("%w: you cannot change your own role or status", ErrValidation)
	}
	if _, err := s.getUser(userID); err != nil {
		return nil, err
	}
	if in.Role != nil && *in.Role != "admin" && *in.Role != "member" {
		return nil, fmt.Errorf("%w: role must be admin or member", ErrValidation)
	}
	// From the request alone, not from u: u was read outside the transaction,
	// and the user may have been made an admin since.
	losesAdmin := (in.Role != nil && *in.Role != "admin") || (in.Disabled != nil && *in.Disabled)

	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if in.Role != nil {
		if _, err := tx.Exec(`UPDATE users SET role = ? WHERE id = ?`, *in.Role, userID); err != nil {
			return nil, err
		}
	}
	if in.Disabled != nil {
		if *in.Disabled {
			if _, err := tx.Exec(`UPDATE users SET disabled_at = COALESCE(disabled_at, ?) WHERE id = ?`, nowUTC(), userID); err != nil {
				return nil, err
			}
			if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = ?`, userID); err != nil {
				return nil, err
			}
		} else if _, err := tx.Exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, userID); err != nil {
			return nil, err
		}
	}
	if losesAdmin {
		if err := keepsAnAdmin(tx); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.getUser(userID)
}

// DeleteUser removes a user who has no history (issues created, comments,
// activity, uploads). Users with history must be disabled instead.
func (s *Store) DeleteUser(actorID, userID string) error {
	if actorID == userID {
		return fmt.Errorf("%w: you cannot delete yourself", ErrValidation)
	}
	if _, err := s.getUser(userID); err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM users WHERE id = ?`, userID); err != nil {
		if strings.Contains(strings.ToUpper(err.Error()), "FOREIGN KEY") {
			return fmt.Errorf("%w: user has issues, comments or activity; disable the account instead", ErrConflict)
		}
		return err
	}
	if err := keepsAnAdmin(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteInvite revokes an unused invite. Used invites are kept as a record.
func (s *Store) DeleteInvite(id string) error {
	var usedBy sql.NullString
	err := s.db.QueryRow(`SELECT used_by FROM invites WHERE id = ?`, id).Scan(&usedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if usedBy.Valid {
		return fmt.Errorf("%w: invite was already used", ErrConflict)
	}
	_, err = s.db.Exec(`DELETE FROM invites WHERE id = ?`, id)
	return err
}
