// Package ipcountry performs local, offline country lookups for UI language
// suggestions. It is deliberately not an access-control or identity signal.
package ipcountry

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

//go:embed data/country-v4.tsv.gz
var bundledIPv4 []byte

//go:embed data/country-v6.tsv.gz
var bundledIPv6 []byte

type countryRange struct {
	first, last netip.Addr
	country     string
}

type Database struct{ ipv4, ipv6 []countryRange }

// New reads compressed IPtoASN-format three-column TSV files. Parsing is
// bounded and validates interval ordering before any database is published.
func New(ipv4, ipv6 io.Reader) (*Database, error) {
	v4, err := readRanges(ipv4, true)
	if err != nil {
		return nil, err
	}
	v6, err := readRanges(ipv6, false)
	if err != nil {
		return nil, err
	}
	return &Database{ipv4: v4, ipv6: v6}, nil
}

func readRanges(source io.Reader, ipv4 bool) ([]countryRange, error) {
	compressed, err := gzip.NewReader(io.LimitReader(source, 16<<20))
	if err != nil {
		return nil, err
	}
	defer compressed.Close()
	bounded := &io.LimitedReader{R: compressed, N: (64 << 20) + 1}
	scanner := bufio.NewScanner(bounded)
	ranges := make([]countryRange, 0, 40000)
	for scanner.Scan() {
		columns := strings.Split(scanner.Text(), "\t")
		if len(columns) != 3 {
			return nil, fmt.Errorf("invalid country database row")
		}
		first, firstErr := netip.ParseAddr(columns[0])
		last, lastErr := netip.ParseAddr(columns[1])
		country := columns[2]
		if firstErr != nil || lastErr != nil || first.Is4() != ipv4 || last.Is4() != ipv4 || first.Compare(last) > 0 || len(country) != 2 || country[0] < 'A' || country[0] > 'Z' || country[1] < 'A' || country[1] > 'Z' {
			return nil, fmt.Errorf("invalid country database interval")
		}
		if len(ranges) > 0 && ranges[len(ranges)-1].last.Compare(first) >= 0 {
			return nil, fmt.Errorf("overlapping or unordered country database")
		}
		ranges = append(ranges, countryRange{first, last, country})
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if bounded.N <= 0 {
		return nil, fmt.Errorf("country database exceeds size limit")
	}
	if len(ranges) == 0 {
		return nil, fmt.Errorf("empty country database")
	}
	return ranges, nil
}

func (db *Database) Lookup(address netip.Addr) (string, bool) {
	if db == nil || !address.IsValid() {
		return "", false
	}
	address = address.Unmap()
	ranges := db.ipv6
	if address.Is4() {
		ranges = db.ipv4
	}
	i := sort.Search(len(ranges), func(i int) bool { return ranges[i].last.Compare(address) >= 0 })
	if i == len(ranges) || ranges[i].first.Compare(address) > 0 || ranges[i].country == "ZZ" {
		return "", false
	}
	return ranges[i].country, true
}

var defaultOnce sync.Once
var defaultDatabase *Database

// LookupCountry uses bundled offline data, or an explicit administrator-owned
// directory. Missing/invalid overrides yield no suggestion without preventing
// application startup. No caller-supplied IP or country header is trusted here.
func LookupCountry(address netip.Addr) (string, bool) {
	defaultOnce.Do(func() {
		defaultDatabase, _ = loadDatabase(strings.TrimSpace(os.Getenv("LOCALE_COUNTRY_DB_DIR")))
	})
	return defaultDatabase.Lookup(address)
}

func loadDatabase(directory string) (*Database, error) {
	if directory == "" {
		return New(bytes.NewReader(bundledIPv4), bytes.NewReader(bundledIPv6))
	}
	v4, err := os.Open(filepath.Join(directory, "country-v4.tsv.gz"))
	if err != nil {
		return nil, err
	}
	defer v4.Close()
	v6, err := os.Open(filepath.Join(directory, "country-v6.tsv.gz"))
	if err != nil {
		return nil, err
	}
	defer v6.Close()
	return New(v4, v6)
}
