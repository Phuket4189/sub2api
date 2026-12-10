package service

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestAccountDeskIntakeSortBeforePagination(t *testing.T) {
	// Exact full SELECT expectation: owner filter and ORDER BY occur before the
	// limit/offset. Equal values break ties by the immutable ID in the same direction.
	columns := []string{"id", "account", "note", "has_mailbox", "created_at", "oauth_row_id", "admin_note", "recharge_cards", "stock_status", "cost_cents", "revenue_cents", "quota_5h_percent", "quota_7d_percent", "quota_checked_at", "admin_key_count", "project_key_count"}
	selectSQL := `SELECT id,account,note,has_mailbox,created_at,oauth_row_id,admin_note,recharge_cards,stock_status,cost_cents,revenue_cents,quota_5h_percent,quota_7d_percent,quota_checked_at,admin_key_count,project_key_count FROM account_desk_intake WHERE owner_id=$1 ORDER BY `
	for _, tc := range []struct{ by, asc, desc string }{
		{"id", "id ASC NULLS LAST", "id DESC NULLS LAST"},
		{"account", `account COLLATE "C" ASC NULLS LAST, id ASC NULLS LAST`, `account COLLATE "C" DESC NULLS LAST, id DESC NULLS LAST`},
		{"created_at", "created_at ASC NULLS LAST, id ASC NULLS LAST", "created_at DESC NULLS LAST, id DESC NULLS LAST"},
		{"stock_status", `stock_status COLLATE "C" ASC NULLS LAST, id ASC NULLS LAST`, `stock_status COLLATE "C" DESC NULLS LAST, id DESC NULLS LAST`},
	} {
		for _, dir := range []string{"asc", "desc"} {
			t.Run(tc.by+"/"+dir, func(t *testing.T) {
				svc, m, _ := intakeFixture(t)
				expected, ids := tc.asc, []int64{310, 912}
				if dir == "desc" {
					expected = tc.desc
					ids = []int64{912, 310}
				}
				m.ExpectBegin()
				m.ExpectQuery(`SELECT COUNT(*) FROM account_desk_intake WHERE owner_id=$1`).WithArgs(int64(17)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(12))
				rows := sqlmock.NewRows(columns)
				for _, id := range ids {
					rows.AddRow(id, "Equal", "note", true, time.Unix(1, 0).UTC(), nil, "", nil, "in_stock", nil, nil, nil, nil, nil, 0, 0)
				}
				m.ExpectQuery(selectSQL+expected+` LIMIT $2 OFFSET $3`).WithArgs(int64(17), 2, int64(4)).WillReturnRows(rows)
				m.ExpectCommit()
				got, err := svc.ListIntake(context.Background(), 17, 3, 2, AccountDeskIntakeSort{By: tc.by, Order: dir})
				require.NoError(t, err)
				require.EqualValues(t, 12, got.Total)
				require.Len(t, got.Items, 2)
				require.Equal(t, ids[0], got.Items[0].ID)
				require.Equal(t, ids[1], got.Items[1].ID)
			})
		}
	}
}

func TestAccountDeskIntakeSortRejectsUntrustedSQL(t *testing.T) {
	svc, m, _ := intakeFixture(t)
	for _, o := range []AccountDeskIntakeSort{
		{By: "id; DROP TABLE account_desk_intake"}, {By: "owner_id"}, {By: "quota_5h_percent"}, {By: "oauth_status"}, {By: "created_at DESC"}, {By: "ID"}, {By: " account"},
		{By: "account", Order: "ASC"}, {Order: "desc; SELECT 1"}, {Order: "desc NULLS FIRST"}, {Order: " desc"},
	} {
		_, err := svc.ListIntake(context.Background(), 17, 1, 25, o)
		require.Error(t, err)
	}
	_, err := svc.ListIntake(context.Background(), 17, 1, 25, AccountDeskIntakeSort{}, AccountDeskIntakeSort{})
	require.Error(t, err)
	require.NoError(t, m.ExpectationsWereMet()) // no SQL, including BEGIN, on rejected sort
}

func TestAccountDeskIntakeEmptySortedPageKeepsCount(t *testing.T) {
	svc, m, _ := intakeFixture(t)
	m.ExpectBegin()
	m.ExpectQuery(intakeCountSQL).WithArgs(int64(19)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	m.ExpectCommit()
	result, err := svc.ListIntake(context.Background(), 19, 5, 25, AccountDeskIntakeSort{By: "account", Order: "asc"})
	require.NoError(t, err)
	require.EqualValues(t, 2, result.Total)
	require.Empty(t, result.Items)
	require.NotNil(t, result.Items)
}
