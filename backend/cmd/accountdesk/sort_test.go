package main

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestRuntimeIntakeAllowsGlobalSortingAndKeepsAuth(t *testing.T) {
	s, m, _ := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "GET", r.Method)
		switch r.URL.Path {
		case mePath:
			fmt.Fprint(w, goodMe)
		case deskPath:
			fmt.Fprint(w, goodDesk)
		default:
			t.Fatal("unexpected upstream route")
		}
	})
	m.ExpectBegin()
	m.ExpectQuery(`SELECT COUNT\(\*\) FROM account_desk_intake WHERE owner_id=\$1`).WithArgs(int64(71)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	m.ExpectCommit()
	require.Equal(t, 200, request(s, "GET", intakePath+"?page=2&page_size=25&sort_by=created_at&sort_order=asc&timezone=Asia%2FShanghai", "one", "").Code)
	require.Equal(t, 401, request(s, "GET", intakePath+"?sort_by=id&sort_order=desc", "", "").Code)
	for _, q := range []string{"sort_by=account&sort_by=id", "sort_order=asc&sort_order=desc", "sort_order=ASC", "sort_by=owner_id", "sort_order=", "sort_by=account%3BSELECT%201"} {
		require.Equal(t, 400, request(s, "GET", intakePath+"?"+q, "one", "").Code)
	}
}
