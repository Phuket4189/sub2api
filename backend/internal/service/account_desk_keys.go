package service

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// This file adds the "platform credential and API key ledger" for the desk.
//
// Design constraints that must not regress:
//   * Only redacted admin-key metadata is ever returned to a caller.
//   * The admin key itself is sealed with the desk's dedicated AES key and is
//     readable only by the same owner that stored it.
//   * A created project key's plaintext is sealed immediately; the list
//     projection can never carry it.
//   * Nothing here mutates the main account table or the scheduler.

var (
	deskPlatformInput    = infraerrors.BadRequest("DESK_PLATFORM_INPUT", "Invalid platform credential or key request")
	deskPlatformConflict = infraerrors.Conflict("DESK_PLATFORM_CONFLICT", "This platform credential or key already exists")
)

const (
	platformCredentialListLimit = 50
	projectKeyMaxName           = 64
)

var projectKeyNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._:-]{0,63}$`)

// DeskPlatformCredential is the safe projection. No ciphertext, no plaintext.
type DeskPlatformCredential struct {
	ID            int64      `json:"id"`
	Label         string     `json:"label"`
	RedactedValue string     `json:"redacted_value"`
	Projects      []string   `json:"projects"`
	CreatedAt     time.Time  `json:"created_at"`
	VerifiedAt    *time.Time `json:"verified_at"`
}

// DeskProjectKey is the safe projection of a created project key.
type DeskProjectKey struct {
	ID            int64     `json:"id"`
	CredentialID  int64     `json:"credential_id"`
	ProjectID     string    `json:"project_id"`
	Name          string    `json:"name"`
	RedactedValue string    `json:"redacted_value"`
	CreatedAt     time.Time `json:"created_at"`
}

// SavePlatformCredential verifies the admin key with a read-only upstream call,
// then stores it sealed together with the redacted value.
func (s *AccountDeskService) SavePlatformCredential(ctx context.Context, owner int64, label, adminKey string) (*DeskPlatformCredential, error) {
	store, ok := s.store.(deskPlatformStore)
	if !ok || s.enc == nil || s.platform == nil {
		return nil, deskUnavailable
	}
	label = strings.TrimSpace(label)
	if label == "" || len(label) > 128 || strings.ContainsRune(label, 0) {
		return nil, deskPlatformInput
	}
	adminKey = strings.TrimSpace(adminKey)
	if !ValidateAdminKeyShape(adminKey) {
		return nil, platformBadKey
	}
	keys, err := s.platform.CheckAdminKey(ctx, adminKey)
	if err != nil {
		return nil, err
	}
	redacted := ""
	if len(keys) > 0 {
		redacted = keys[0].RedactedValue
	}
	if redacted == "" {
		// The key is valid but the provider returned no redacted value; derive a
		// non-reversible marker so the UI still has a stable label.
		redacted = "sk-admin-..."
	}
	sealed, err := s.sealPlatform(owner, adminKey)
	if err != nil {
		return nil, deskUnavailable
	}
	now := time.Now().UTC()
	return store.insertPlatformCredential(ctx, owner, label, redacted, sealed, now)
}

func (s *AccountDeskService) sealPlatform(owner int64, adminKey string) (string, error) {
	b, err := json.Marshal(struct {
		Purpose string `json:"purpose"`
		Owner   int64  `json:"owner"`
		Key     string `json:"key"`
	}{Purpose: "desk_platform_admin_key/v1", Owner: owner, Key: adminKey})
	if err != nil {
		return "", deskUnavailable
	}
	v, err := s.enc.Encrypt(string(b))
	if err != nil || v == "" || v == string(b) {
		return "", deskUnavailable
	}
	return v, nil
}

func (s *AccountDeskService) openPlatform(owner int64, sealed string) (string, error) {
	raw, err := s.enc.Decrypt(sealed)
	if err != nil {
		return "", deskUnavailable
	}
	var v struct {
		Purpose string `json:"purpose"`
		Owner   int64  `json:"owner"`
		Key     string `json:"key"`
	}
	if json.Unmarshal([]byte(raw), &v) != nil || v.Purpose != "desk_platform_admin_key/v1" || v.Owner != owner || !ValidateAdminKeyShape(v.Key) {
		return "", deskUnavailable
	}
	return v.Key, nil
}

func (s *AccountDeskService) ListPlatformCredentials(ctx context.Context, owner int64) ([]DeskPlatformCredential, error) {
	store, ok := s.store.(deskPlatformStore)
	if !ok {
		return nil, deskUnavailable
	}
	return store.listPlatformCredentials(ctx, owner, platformCredentialListLimit)
}

func (s *AccountDeskService) DeletePlatformCredential(ctx context.Context, owner, id int64) error {
	store, ok := s.store.(deskPlatformStore)
	if !ok || id <= 0 {
		return deskPlatformInput
	}
	return store.deletePlatformCredential(ctx, owner, id)
}

// SyncPlatformProjects refreshes the cached project list for a stored credential.
func (s *AccountDeskService) SyncPlatformProjects(ctx context.Context, owner, credentialID int64) (*DeskPlatformCredential, error) {
	store, ok := s.store.(deskPlatformStore)
	if !ok || s.platform == nil || s.enc == nil || credentialID <= 0 {
		return nil, deskPlatformInput
	}
	sealed, err := store.platformCredentialSecret(ctx, owner, credentialID)
	if err != nil {
		return nil, err
	}
	key, err := s.openPlatform(owner, sealed)
	if err != nil {
		return nil, err
	}
	projects, err := s.platform.ListProjects(ctx, key)
	if err != nil {
		return nil, err
	}
	ids := make([]string, 0, len(projects))
	for _, p := range projects {
		ids = append(ids, p.ID)
	}
	return store.updatePlatformProjects(ctx, owner, credentialID, ids, time.Now().UTC())
}

// CreateProjectKey creates one project API key and seals its plaintext value.
// The plaintext is returned to the caller exactly once, inside CreatedKey.
type CreatedProjectKeyResult struct {
	Key           DeskProjectKey `json:"key"`
	PlaintextOnce string         `json:"plaintext_once"`
}

func (s *AccountDeskService) CreateProjectKey(ctx context.Context, owner, credentialID int64, projectID, name string) (*CreatedProjectKeyResult, error) {
	store, ok := s.store.(deskPlatformStore)
	if !ok || s.platform == nil || s.enc == nil || credentialID <= 0 {
		return nil, deskPlatformInput
	}
	projectID = strings.TrimSpace(projectID)
	name = strings.TrimSpace(name)
	if name == "" || len(name) > projectKeyMaxName || !projectKeyNamePattern.MatchString(name) {
		return nil, deskPlatformInput
	}
	sealed, err := store.platformCredentialSecret(ctx, owner, credentialID)
	if err != nil {
		return nil, err
	}
	adminKey, err := s.openPlatform(owner, sealed)
	if err != nil {
		return nil, err
	}
	if !store.platformProjectAllowed(ctx, owner, credentialID, projectID) {
		return nil, platformKeyMissing
	}
	created, err := s.platform.CreateProjectKey(ctx, adminKey, projectID, name)
	if err != nil {
		return nil, err
	}
	sealedKey, err := s.sealPlatform(owner, created.Value)
	if err != nil {
		// The upstream key now exists and cannot be recovered. Report a clear,
		// non-secret error so the operator can revoke it upstream.
		return nil, infraerrors.New(500, "DESK_KEY_NOT_STORED", "The provider created a key but it could not be stored; revoke it in the provider dashboard")
	}
	row, err := store.insertProjectKey(ctx, owner, credentialID, created.ProjectID, created.Name, created.Redacted, sealedKey, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	return &CreatedProjectKeyResult{Key: *row, PlaintextOnce: created.Value}, nil
}

func (s *AccountDeskService) ListProjectKeys(ctx context.Context, owner int64) ([]DeskProjectKey, error) {
	store, ok := s.store.(deskPlatformStore)
	if !ok {
		return nil, deskUnavailable
	}
	return store.listProjectKeys(ctx, owner, platformCredentialListLimit)
}

// deskPlatformStore is implemented by *entAccountDeskStore.
type deskPlatformStore interface {
	insertPlatformCredential(context.Context, int64, string, string, string, time.Time) (*DeskPlatformCredential, error)
	listPlatformCredentials(context.Context, int64, int) ([]DeskPlatformCredential, error)
	deletePlatformCredential(context.Context, int64, int64) error
	platformCredentialSecret(context.Context, int64, int64) (string, error)
	updatePlatformProjects(context.Context, int64, int64, []string, time.Time) (*DeskPlatformCredential, error)
	platformProjectAllowed(context.Context, int64, int64, string) bool
	insertProjectKey(context.Context, int64, int64, string, string, string, string, time.Time) (*DeskProjectKey, error)
	listProjectKeys(context.Context, int64, int) ([]DeskProjectKey, error)
}
