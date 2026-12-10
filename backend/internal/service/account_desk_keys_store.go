package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// SQL for the desk's platform credential ledger. Every statement is
// owner-scoped so one administrator can never read another's material.

const credPublicColumns = `id,label,redacted_value,projects,verified_at,created_at`

func scanCredential(scan func(...any) error) (*DeskPlatformCredential, error) {
	var (
		c           DeskPlatformCredential
		projectsRaw []byte
		verifiedAt  sql.NullTime
		createdAt   time.Time
	)
	if err := scan(&c.ID, &c.Label, &c.RedactedValue, &projectsRaw, &verifiedAt, &createdAt); err != nil {
		return nil, err
	}
	c.CreatedAt = createdAt
	if verifiedAt.Valid {
		v := verifiedAt.Time
		c.VerifiedAt = &v
	}
	c.Projects = decodeProjects(projectsRaw)
	return &c, nil
}

func decodeProjects(raw []byte) []string {
	out := []string{}
	if len(raw) == 0 {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = []string{}
	}
	return out
}

func encodeProjects(ids []string) string {
	if ids == nil {
		ids = []string{}
	}
	b, err := json.Marshal(ids)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func (s *entAccountDeskStore) insertPlatformCredential(ctx context.Context, owner int64, label, redacted, sealed string, now time.Time) (*DeskPlatformCredential, error) {
	rows, err := s.client.QueryContext(ctx, `INSERT INTO account_desk_platform_credentials(owner_id,label,redacted_value,sealed_key,verified_at,projects) VALUES($1,$2,$3,$4,$5,'[]'::jsonb) RETURNING `+credPublicColumns, owner, label, redacted, sealed, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		if e := rows.Err(); e != nil {
			return nil, e
		}
		return nil, sql.ErrNoRows
	}
	c, err := scanCredential(rows.Scan)
	if err != nil {
		return nil, err
	}
	return c, rows.Close()
}

func (s *entAccountDeskStore) listPlatformCredentials(ctx context.Context, owner int64, limit int) ([]DeskPlatformCredential, error) {
	rows, err := s.client.QueryContext(ctx, `SELECT `+credPublicColumns+` FROM account_desk_platform_credentials WHERE owner_id=$1 ORDER BY id DESC LIMIT $2`, owner, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DeskPlatformCredential{}
	for rows.Next() {
		c, err := scanCredential(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func (s *entAccountDeskStore) deletePlatformCredential(ctx context.Context, owner, id int64) error {
	res, err := s.client.ExecContext(ctx, `DELETE FROM account_desk_platform_credentials WHERE owner_id=$1 AND id=$2`, owner, id)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return deskNotFound
	}
	return nil
}

func (s *entAccountDeskStore) platformCredentialSecret(ctx context.Context, owner, id int64) (string, error) {
	var sealed string
	rows, err := s.client.QueryContext(ctx, `SELECT sealed_key FROM account_desk_platform_credentials WHERE owner_id=$1 AND id=$2`, owner, id)
	if err == nil {
		if rows.Next() {
			err = rows.Scan(&sealed)
		} else if rows.Err() == nil {
			err = sql.ErrNoRows
		} else {
			err = rows.Err()
		}
		_ = rows.Close()
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", deskNotFound
	}
	if err != nil {
		return "", err
	}
	if sealed == "" {
		return "", deskUnavailable
	}
	return sealed, nil
}

func (s *entAccountDeskStore) updatePlatformProjects(ctx context.Context, owner, id int64, ids []string, now time.Time) (*DeskPlatformCredential, error) {
	rows, err := s.client.QueryContext(ctx, `UPDATE account_desk_platform_credentials SET projects=$3::jsonb, verified_at=$4 WHERE owner_id=$1 AND id=$2 RETURNING `+credPublicColumns, owner, id, encodeProjects(ids), now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		if e := rows.Err(); e != nil {
			return nil, e
		}
		return nil, deskNotFound
	}
	c, err := scanCredential(rows.Scan)
	if err != nil {
		return nil, err
	}
	return c, rows.Close()
}

// platformProjectAllowed requires that the project was observed from the
// provider for this credential, so an arbitrary string cannot be injected.
func (s *entAccountDeskStore) platformProjectAllowed(ctx context.Context, owner, credentialID int64, projectID string) bool {
	var projectsRaw []byte
	rows, err := s.client.QueryContext(ctx, `SELECT projects FROM account_desk_platform_credentials WHERE owner_id=$1 AND id=$2`, owner, credentialID)
	if err != nil {
		return false
	}
	defer rows.Close()
	if !rows.Next() {
		return false
	}
	if rows.Scan(&projectsRaw) != nil {
		return false
	}
	for _, id := range decodeProjects(projectsRaw) {
		if id == projectID {
			return true
		}
	}
	return false
}

const keyPublicColumns = `id,credential_id,project_id,name,redacted_value,created_at`

func (s *entAccountDeskStore) insertProjectKey(ctx context.Context, owner, credentialID int64, projectID, name, redacted, sealed string, now time.Time) (*DeskProjectKey, error) {
	rows, err := s.client.QueryContext(ctx, `INSERT INTO account_desk_project_keys(owner_id,credential_id,project_id,name,redacted_value,sealed_key,created_at) VALUES($1,$2,$3,$4,$5,$6,$7) RETURNING `+keyPublicColumns, owner, credentialID, projectID, name, redacted, sealed, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		if e := rows.Err(); e != nil {
			return nil, e
		}
		return nil, sql.ErrNoRows
	}
	var k DeskProjectKey
	if err := rows.Scan(&k.ID, &k.CredentialID, &k.ProjectID, &k.Name, &k.RedactedValue, &k.CreatedAt); err != nil {
		return nil, err
	}
	return &k, rows.Close()
}

func (s *entAccountDeskStore) listProjectKeys(ctx context.Context, owner int64, limit int) ([]DeskProjectKey, error) {
	rows, err := s.client.QueryContext(ctx, `SELECT `+keyPublicColumns+` FROM account_desk_project_keys WHERE owner_id=$1 ORDER BY id DESC LIMIT $2`, owner, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DeskProjectKey{}
	for rows.Next() {
		var k DeskProjectKey
		if err := rows.Scan(&k.ID, &k.CredentialID, &k.ProjectID, &k.Name, &k.RedactedValue, &k.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// readEntry loads one desk entry without taking a write lock or mutating state.
func (s *entAccountDeskStore) readEntry(ctx context.Context, owner, id int64) (*deskEntry, error) {
	rows, err := s.client.QueryContext(ctx, `SELECT `+deskPublicColumns+`,identity_hash,ciphertext,revision FROM account_desk_entries WHERE owner_id=$1 AND id=$2`, owner, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	d := &deskEntry{owner: owner}
	if err := deskScanOne(rows, append(d.scanArgs(), &d.identity, &d.ciphertext, &d.revision)...); err != nil {
		return nil, err
	}
	return d, nil
}
