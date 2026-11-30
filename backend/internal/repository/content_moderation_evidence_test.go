package repository

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

func TestCyberEvidenceExpiredHiddenFromLogQueries(t *testing.T) {
	clauses, _ := buildContentModerationLogWhere(service.ContentModerationLogFilter{})
	where := strings.Join(clauses, " AND ")
	for _, part := range []string{"cyber_policy", "cyber_evidence,expires_at", "> NOW()", "IS NULL"} {
		if !strings.Contains(where, part) {
			t.Fatalf("expiry predicate missing %q: %s", part, where)
		}
	}
}

func TestCyberEvidenceCleanupIncludesFixedExpiryAndLegacyRetention(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	hitBefore := time.Now().AddDate(0, 0, -7)
	nonHitBefore := time.Now().AddDate(0, 0, -3)
	mock.ExpectExec("DELETE FROM content_moderation_logs.*WHERE flagged = TRUE AND " + regexp.QuoteMeta("(created_at < $1") + ".*cyber_evidence,expires_at.*").WithArgs(hitBefore).WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec("DELETE FROM content_moderation_logs.*WHERE flagged = FALSE AND created_at < " + regexp.QuoteMeta("$1")).WithArgs(nonHitBefore).WillReturnResult(sqlmock.NewResult(0, 0))
	repo := &contentModerationRepository{db: db}
	result, err := repo.CleanupExpiredLogs(context.Background(), hitBefore, nonHitBefore)
	if err != nil {
		t.Fatal(err)
	}
	if result.DeletedHit != 2 {
		t.Fatal(result)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
