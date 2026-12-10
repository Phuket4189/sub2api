package admin

import (
	"net/url"
	"regexp"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestAccountDeskIntakeSortQueryValidation(t *testing.T) {
	for _, q := range []string{
		"sort_by=", "sort_order=", "sort_by=id&sort_by=account", "sort_order=asc&sort_order=asc", "sort_by=id&sort_%62y=account",
		"sort_by=owner_id", "sort_by=quota_5h_percent", "sort_by=account%20DESC", "sort_by=" + url.QueryEscape("id; DELETE FROM account_desk_intake"),
		"sort_order=ASC", "sort_order=DESC", "sort_order=desc%20", "sort_order=asc%3BSELECT%201", "other=1", "page=1&page=2", "page_size=25&page_size=25", "sort_by=%zz", "timezone=UTC&timezone=UTC",
	} {
		t.Run(q, func(t *testing.T) {
			w := intakeRequest(NewAccountDeskHandler(nil), "GET", "/intake?"+q, "")
			require.Equal(t, 400, w.Code)
			require.NotContains(t, w.Body.String(), "DELETE")
		})
	}
}

func TestAccountDeskIntakeSortHandlerUsesWhitelistedSQL(t *testing.T) {
	for _, tc := range []struct{ query, order string }{
		{"", "id DESC NULLS LAST"},
		{"sort_order=asc", "id ASC NULLS LAST"},
		{"sort_by=account", `account COLLATE "C" DESC NULLS LAST, id DESC NULLS LAST`},
		{"sort_by=created_at&sort_order=asc&timezone=Asia%2FShanghai", "created_at ASC NULLS LAST, id ASC NULLS LAST"},
		{"sort_by=stock_status&sort_order=desc", `stock_status COLLATE "C" DESC NULLS LAST, id DESC NULLS LAST`},
	} {
		t.Run(tc.query, func(t *testing.T) {
			db, m, e := sqlmock.New()
			require.NoError(t, e)
			defer db.Close()
			client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
			h := NewAccountDeskHandler(service.NewAccountDeskService(service.NewEntAccountDeskStore(client), nil, nil, nil))
			m.ExpectBegin()
			m.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM account_desk_intake WHERE owner_id=$1`)).WithArgs(int64(17)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(3))
			m.ExpectQuery(`^SELECT id,account,note,has_mailbox,created_at,oauth_row_id,admin_note,recharge_cards,stock_status,cost_cents,revenue_cents,quota_5h_percent,quota_7d_percent,quota_checked_at,admin_key_count,project_key_count FROM account_desk_intake WHERE owner_id=\$1 ORDER BY `+regexp.QuoteMeta(tc.order)+` LIMIT \$2 OFFSET \$3$`).WithArgs(int64(17), 1, int64(1)).WillReturnRows(sqlmock.NewRows([]string{"id"}))
			m.ExpectCommit()
			w := intakeRequest(h, "GET", "/intake?page=2&page_size=1&"+tc.query, "")
			require.Equal(t, 200, w.Code)
			require.Contains(t, w.Body.String(), `"total":3`)
			require.NoError(t, m.ExpectationsWereMet())
		})
	}
}
