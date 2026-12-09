package query

import (
	"testing"
	"time"
)

func TestParseSQLiteTime(t *testing.T) {
	want := time.Date(2026, 12, 9, 1, 59, 10, 585553000, time.UTC)
	cases := []string{
		"2026-12-09 01:59:10.585553 +0000 UTC",                // dbTime output
		"2026-12-09 01:59:10.585553 +0000 UTC m=+1.167159835", // legacy, monotonic suffix
		"2026-12-08 22:59:10.585553 -0300 -03 m=+1.167159835", // legacy, local zone
		"2026-12-09T01:59:10.585553Z",
	}
	for _, s := range cases {
		got, err := parseSQLiteTime(s)
		if err != nil {
			t.Errorf("%q: %v", s, err)
			continue
		}
		if !got.Equal(want) {
			t.Errorf("%q: got %v, want %v", s, got, want)
		}
	}
}

func TestDBTimeIsUTCWithoutMonotonic(t *testing.T) {
	s := dbTime(time.Now()).String()
	if want := "+0000 UTC"; len(s) < len(want) || s[len(s)-len(want):] != want {
		t.Fatalf("dbTime string %q must end in %q with no monotonic suffix", s, want)
	}
}
