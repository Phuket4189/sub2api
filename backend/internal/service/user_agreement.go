package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

var (
	ErrUserAgreementUnavailable     = infraerrors.New(http.StatusServiceUnavailable, "USER_AGREEMENT_UNAVAILABLE", "Published agreements are temporarily unavailable")
	ErrUserAgreementChanged         = infraerrors.New(http.StatusConflict, "USER_AGREEMENT_CHANGED", "The agreements have changed; read the current version before accepting")
	ErrUserAgreementConsentRequired = infraerrors.BadRequest("USER_AGREEMENT_CONSENT_REQUIRED", "Explicit agreement consent is required")
)

// UserAgreementAppendWriter is deliberately optional: existing setting mocks and
// integrations need not implement it. Accepting an agreement, however, requires
// an atomic insert that cannot overwrite the first acknowledgement.
type UserAgreementAppendWriter interface {
	SetIfAbsent(ctx context.Context, key, value string) error
}

type UserAgreementDocumentDigest struct {
	ID            string `json:"id"`
	ContentSHA256 string `json:"content_sha256"`
}

type UserAgreementAcknowledgement struct {
	UserID     int64                         `json:"user_id"`
	Revision   string                        `json:"revision"`
	Language   string                        `json:"language"`
	AcceptedAt time.Time                     `json:"accepted_at"`
	Documents  []UserAgreementDocumentDigest `json:"documents"`
}

type UserAgreementStatus struct {
	Enabled         bool                          `json:"enabled"`
	Ready           bool                          `json:"ready"`
	Required        bool                          `json:"required"`
	Revision        string                        `json:"revision"`
	UpdatedAt       string                        `json:"updated_at"`
	Documents       []LoginAgreementDocument      `json:"documents"`
	Acknowledgement *UserAgreementAcknowledgement `json:"acknowledgement,omitempty"`
}

type UserAgreementAcceptInput struct {
	UserID   int64
	Revision string
	Accepted bool
	Language string
}

func userAgreementAcknowledgementKey(userID int64, revision string) string {
	return "user_agreement_ack:" + strconv.FormatInt(userID, 10) + ":" + revision
}

// validatePublishedUserAgreementDocuments validates actual configured content.
// Empty settings must never silently become acceptance of the built-in drafts.
func validatePublishedUserAgreementDocuments(documents []LoginAgreementDocument) error {
	if len(documents) == 0 {
		return infraerrors.BadRequest("USER_AGREEMENT_DOCUMENTS_REQUIRED", "Publish agreement documents before enabling confirmation")
	}
	seen := make(map[string]bool, len(documents))
	for _, document := range documents {
		if strings.TrimSpace(document.ID) == "" || strings.TrimSpace(document.Title) == "" || strings.TrimSpace(document.ContentMD) == "" {
			return infraerrors.BadRequest("USER_AGREEMENT_DOCUMENTS_REQUIRED", "Every published agreement must have an ID, title and non-empty content")
		}
		if seen[document.ID] || len(document.Title) > 80 || len(document.ContentMD) > 200*1024 {
			return infraerrors.BadRequest("USER_AGREEMENT_DOCUMENTS_INVALID", "Published agreement IDs must be unique and content must meet the size limits")
		}
		seen[document.ID] = true
	}
	return nil
}

func userAgreementDocumentDigests(documents []LoginAgreementDocument) []UserAgreementDocumentDigest {
	digests := make([]UserAgreementDocumentDigest, 0, len(documents))
	for _, document := range documents {
		sum := sha256.Sum256([]byte(document.ContentMD))
		digests = append(digests, UserAgreementDocumentDigest{ID: document.ID, ContentSHA256: hex.EncodeToString(sum[:])})
	}
	return digests
}

func validUserAgreementAcknowledgement(ack *UserAgreementAcknowledgement, userID int64, status *UserAgreementStatus) bool {
	if ack.UserID != userID || ack.Revision != status.Revision || ack.AcceptedAt.IsZero() || (ack.Language != "zh" && ack.Language != "en") {
		return false
	}
	digests := userAgreementDocumentDigests(status.Documents)
	if len(ack.Documents) != len(digests) {
		return false
	}
	for i, digest := range digests {
		if ack.Documents[i] != digest {
			return false
		}
	}
	return true
}

func (s *SettingService) GetUserAgreementStatus(ctx context.Context, userID int64) (*UserAgreementStatus, error) {
	if userID <= 0 {
		return nil, infraerrors.Unauthorized("UNAUTHORIZED", "User authentication is required")
	}
	if s == nil || s.settingRepo == nil {
		return nil, ErrUserAgreementUnavailable
	}
	values, err := s.settingRepo.GetMultiple(ctx, []string{SettingKeyLoginAgreementEnabled, SettingKeyLoginAgreementUpdatedAt, SettingKeyLoginAgreementDocuments})
	if err != nil {
		return nil, ErrUserAgreementUnavailable.WithCause(err)
	}
	enabled := strings.TrimSpace(values[SettingKeyLoginAgreementEnabled])
	if enabled != "" && enabled != "true" && enabled != "false" {
		return nil, ErrUserAgreementUnavailable
	}
	status := &UserAgreementStatus{
		Enabled:   enabled == "true",
		UpdatedAt: strings.TrimSpace(values[SettingKeyLoginAgreementUpdatedAt]),
		Documents: []LoginAgreementDocument{},
	}
	if status.UpdatedAt == "" {
		status.UpdatedAt = defaultLoginAgreementDate
	}
	var documents []LoginAgreementDocument
	if err := json.Unmarshal([]byte(values[SettingKeyLoginAgreementDocuments]), &documents); err == nil {
		status.Documents = normalizeLoginAgreementDocuments(documents)
		status.Ready = len(status.Documents) == len(documents) && validatePublishedUserAgreementDocuments(status.Documents) == nil
	}
	status.Revision = buildLoginAgreementRevision(status.UpdatedAt, status.Documents)
	if !status.Enabled {
		return status, nil
	}
	if !status.Ready {
		return nil, ErrUserAgreementUnavailable
	}
	raw, err := s.settingRepo.GetValue(ctx, userAgreementAcknowledgementKey(userID, status.Revision))
	if errors.Is(err, ErrSettingNotFound) {
		status.Required = true
		return status, nil
	}
	if err != nil {
		return nil, ErrUserAgreementUnavailable.WithCause(err)
	}
	var acknowledgement UserAgreementAcknowledgement
	if err := json.Unmarshal([]byte(raw), &acknowledgement); err != nil || !validUserAgreementAcknowledgement(&acknowledgement, userID, status) {
		return nil, ErrUserAgreementUnavailable
	}
	status.Acknowledgement = &acknowledgement
	return status, nil
}

func (s *SettingService) AcceptUserAgreement(ctx context.Context, input UserAgreementAcceptInput) (*UserAgreementStatus, error) {
	if !input.Accepted {
		return nil, ErrUserAgreementConsentRequired
	}
	language := strings.ToLower(strings.TrimSpace(input.Language))
	if language != "zh" && language != "en" {
		return nil, infraerrors.BadRequest("USER_AGREEMENT_LANGUAGE_INVALID", "Agreement language must be zh or en")
	}
	status, err := s.GetUserAgreementStatus(ctx, input.UserID)
	if err != nil {
		return nil, err
	}
	if !status.Enabled || !status.Ready {
		return nil, ErrUserAgreementUnavailable
	}
	if input.Revision != status.Revision {
		return nil, ErrUserAgreementChanged
	}
	if !status.Required {
		return status, nil
	}
	writer, ok := s.settingRepo.(UserAgreementAppendWriter)
	if !ok {
		return nil, ErrUserAgreementUnavailable
	}
	acknowledgement := UserAgreementAcknowledgement{
		UserID: input.UserID, Revision: status.Revision, Language: language,
		AcceptedAt: time.Now().UTC(), Documents: userAgreementDocumentDigests(status.Documents),
	}
	payload, err := json.Marshal(acknowledgement)
	if err != nil {
		return nil, ErrUserAgreementUnavailable.WithCause(err)
	}
	if err := writer.SetIfAbsent(ctx, userAgreementAcknowledgementKey(input.UserID, status.Revision), string(payload)); err != nil {
		return nil, ErrUserAgreementUnavailable.WithCause(err)
	}
	// Reload both the published revision and the winning acknowledgement. A
	// concurrent policy publication or acceptance must not release the old gate.
	nextStatus, err := s.GetUserAgreementStatus(ctx, input.UserID)
	if err != nil {
		return nil, err
	}
	if nextStatus.Revision != input.Revision {
		return nil, ErrUserAgreementChanged
	}
	return nextStatus, nil
}

// validateUserAgreementSettingsUpdates runs after omitted fields are removed so
// an unrelated partial settings save cannot disable or accidentally republish
// agreements. Disabling confirmation always remains available for recovery.
func (s *SettingService) validateUserAgreementSettingsUpdates(ctx context.Context, updates map[string]string) error {
	enabled, changesEnabled := updates[SettingKeyLoginAgreementEnabled]
	_, changesDocuments := updates[SettingKeyLoginAgreementDocuments]
	if !changesEnabled && !changesDocuments {
		return nil
	}
	if !changesEnabled {
		var err error
		enabled, err = s.settingRepo.GetValue(ctx, SettingKeyLoginAgreementEnabled)
		if errors.Is(err, ErrSettingNotFound) {
			enabled = "false"
		} else if err != nil {
			return ErrUserAgreementUnavailable.WithCause(err)
		}
	}
	if enabled == "false" || enabled == "" {
		return nil
	}
	if enabled != "true" {
		return ErrUserAgreementUnavailable
	}
	raw, changesDocuments := updates[SettingKeyLoginAgreementDocuments]
	if !changesDocuments {
		var err error
		raw, err = s.settingRepo.GetValue(ctx, SettingKeyLoginAgreementDocuments)
		if err != nil {
			if errors.Is(err, ErrSettingNotFound) {
				return validatePublishedUserAgreementDocuments(nil)
			}
			return ErrUserAgreementUnavailable.WithCause(err)
		}
	}
	var documents []LoginAgreementDocument
	if err := json.Unmarshal([]byte(raw), &documents); err != nil {
		return infraerrors.BadRequest("USER_AGREEMENT_DOCUMENTS_INVALID", "Published agreement documents are invalid")
	}
	return validatePublishedUserAgreementDocuments(documents)
}
