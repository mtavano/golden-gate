package query_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/mtavano/golden-gate/internal/models"
	"github.com/mtavano/golden-gate/internal/storage"
	"github.com/mtavano/golden-gate/internal/storage/query"
	"github.com/mtavano/golden-gate/internal/storage/storagetest"
)

func insert(t *testing.T, db *storage.SqlStore, l *models.RequestLog) {
	t.Helper()
	tx, err := db.BeginTx(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := query.InsertRequestLog(tx, l); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestRequestLogsRoundTrip(t *testing.T) {
	storagetest.Each(t, func(t *testing.T, db *storage.SqlStore) {
		now := time.Now()
		insert(t, db, &models.RequestLog{
			ServiceName:   "pagos",
			Method:        http.MethodPost,
			URL:           "https://pagos.example.com/v1/charges",
			Timestamp:     now,
			Headers:       http.Header{"Content-Type": {"application/json"}},
			Query:         map[string][]string{"page": {"2"}},
			Body:          []byte(`{"amount":15990}`),
			BodyTruncated: true,
			DurationMs:    42,
			CreatedAt:     now,
			Response: &models.ResponseLog{
				StatusCode:    201,
				Headers:       http.Header{"X-Id": {"ch_1"}},
				Body:          []byte(`{"id":"ch_1"}`),
				BodyTruncated: false,
			},
		})
		insert(t, db, &models.RequestLog{
			ServiceName: "pagos", Method: http.MethodGet, URL: "https://pagos.example.com/v1/x",
			Timestamp: now.Add(-48 * time.Hour), CreatedAt: now.Add(-48 * time.Hour),
		})
		insert(t, db, &models.RequestLog{
			ServiceName: "otro", Method: http.MethodGet, URL: "https://otro.example.com",
			Timestamp: now, CreatedAt: now,
		})

		// Time-range filter: only the recent "pagos" log.
		logs, err := query.SelectRequestLogs(db, &query.SelectRequestLogsQuery{
			ServiceName: "pagos",
			From:        now.Add(-time.Hour).UTC(),
			To:          now.Add(time.Hour).UTC(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(logs) != 1 {
			t.Fatalf("expected 1 log in range, got %d", len(logs))
		}
		l := logs[0]
		if l.Method != http.MethodPost || string(l.Body) != `{"amount":15990}` || !l.BodyTruncated || l.DurationMs != 42 {
			t.Fatalf("request fields: %+v", l)
		}
		if l.Headers["Content-Type"][0] != "application/json" || l.Query["page"][0] != "2" {
			t.Fatalf("headers/query: %v %v", l.Headers, l.Query)
		}
		if l.Response == nil || l.Response.StatusCode != 201 || string(l.Response.Body) != `{"id":"ch_1"}` || l.Response.BodyTruncated {
			t.Fatalf("response: %+v", l.Response)
		}
		if d := l.Timestamp.Sub(now); d > time.Millisecond || d < -time.Millisecond {
			t.Fatalf("timestamp drift %v", d)
		}

		n, err := query.CountRequestLogs(db, &query.CountRequestLogsQuery{ServiceName: "pagos"})
		if err != nil || n != 2 {
			t.Fatalf("count = %d, err %v", n, err)
		}

		stats, err := query.CountByService(db)
		if err != nil {
			t.Fatal(err)
		}
		s := stats["pagos"]
		if s.Count != 2 || s.LastRequestAt == nil {
			t.Fatalf("stats: %+v", s)
		}
		if d := s.LastRequestAt.Sub(now); d > time.Second || d < -time.Second {
			t.Fatalf("last request at %v, want ~%v", s.LastRequestAt, now)
		}
	})
}

func TestSettings(t *testing.T) {
	storagetest.Each(t, func(t *testing.T, db *storage.SqlStore) {
		if _, ok, err := query.GetSetting(db, "k"); err != nil || ok {
			t.Fatalf("missing key: ok=%v err=%v", ok, err)
		}
		for _, v := range []string{"uno", "dos"} { // insert, then upsert
			if err := query.SetSetting(db, "k", v); err != nil {
				t.Fatal(err)
			}
			got, ok, err := query.GetSetting(db, "k")
			if err != nil || !ok || got != v {
				t.Fatalf("got %q ok=%v err=%v, want %q", got, ok, err, v)
			}
		}
		if err := query.DeleteSetting(db, "k"); err != nil {
			t.Fatal(err)
		}
		if _, ok, _ := query.GetSetting(db, "k"); ok {
			t.Fatal("key should be gone")
		}
	})
}
