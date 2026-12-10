package repository

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/migrations"
)

func TestMonitorPackageMigrationCRLFCompatibility(t *testing.T) {
	const name = "904_monitor_package_alignment.sql"
	content, err := migrations.FS.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	checksum := func(s string) string {
		sum := sha256.Sum256([]byte(strings.TrimSpace(s)))
		return hex.EncodeToString(sum[:])
	}
	lfContent := strings.ReplaceAll(string(content), "\r\n", "\n")
	lf := checksum(lfContent)
	crlf := checksum(strings.ReplaceAll(lfContent, "\n", "\r\n"))
	if lf != "c6f07025e831602131a72f7621f315ed774258e8fd2c86cd0c3cc0a4e856a2b6" {
		t.Fatalf("canonical migration changed: %s", lf)
	}
	if crlf != "678bf4a9737a52d2ec0d4e0d3428ae5c89307d963147af9f6264e1969d20ba27" {
		t.Fatalf("CRLF migration does not match the deployed checksum: %s", crlf)
	}
	edited := checksum(lfContent + "\nSELECT 1;")
	for _, tc := range []struct {
		name, migration, db, file string
		want                      bool
	}{
		{"deployed CRLF to canonical LF", name, crlf, lf, true},
		{"canonical LF to deployed CRLF", name, lf, crlf, true},
		{"modified SQL file", name, crlf, edited, false},
		{"unknown database checksum", name, edited, lf, false},
		{"different migration", "903_monitor_components.sql", crlf, lf, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isMigrationChecksumCompatible(tc.migration, tc.db, tc.file); got != tc.want {
				t.Fatalf("isMigrationChecksumCompatible() = %v, want %v", got, tc.want)
			}
		})
	}
}
