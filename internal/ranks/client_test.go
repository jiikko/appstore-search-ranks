package ranks

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeClock は、待った時間だけ進む時計。実時間を待たずに、間隔と待ちの長さを数える。
type fakeClock struct {
	mu    sync.Mutex
	now   time.Time
	slept []time.Duration
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)}
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.slept = append(f.slept, d)
	f.now = f.now.Add(d)
	return nil
}

func (f *fakeClock) total() (sum time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, d := range f.slept {
		sum += d
	}
	return sum
}

func testClient(url string, interval time.Duration, backoff ...time.Duration) (*Client, *fakeClock) {
	fc := newFakeClock()
	c := NewClient(url, interval, backoff)
	c.Now, c.Sleep = fc.Now, fc.Sleep
	return c, fc
}

// body は、実際の応答に近い形 (名前・開発者名・画像の URL を含む) の JSON を返す。
func body(ids ...int64) string {
	var items []string
	for _, id := range ids {
		items = append(items, fmt.Sprintf(
			`{"trackId":%d,"trackName":"SECRET NAME %d","artistName":"SECRET SELLER","artworkUrl100":"https://example.com/secret-icon.png","description":"SECRET DESCRIPTION"}`, id, id))
	}
	return fmt.Sprintf(`{"resultCount":%d,"results":[%s]}`, len(ids), strings.Join(items, ","))
}

func serve(t *testing.T, h http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv
}

func TestSearchOK(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		want := map[string]string{"term": "動画 再生", "country": "jp", "entity": "macSoftware", "limit": "50"}
		for k, v := range want {
			if q.Get(k) != v {
				t.Errorf("query %s = %q, want %q", k, q.Get(k), v)
			}
		}
		fmt.Fprint(w, body(30, 10, 20))
	})
	c, _ := testClient(srv.URL, 0)
	res, err := c.Search(context.Background(), "動画 再生", "jp", "macSoftware")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.TrackIDs, []int64{30, 10, 20}) || res.ResultCount != 3 {
		t.Fatalf("got %+v, want ids in response order", res)
	}
}

func TestSearchFailures(t *testing.T) {
	respond := func(status int, payload string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			fmt.Fprint(w, payload)
		}
	}
	tests := []struct {
		name         string
		handler      http.HandlerFunc
		wantReason   string
		wantRequests int
	}{
		{"resultCount 0", respond(200, `{"resultCount":0,"results":[]}`), "no results", 1},
		{"invalid json", respond(200, `not json`), "invalid json", 1},
		{"missing results", respond(200, `{"resultCount":2}`), "unexpected json shape", 1},
		{"missing resultCount", respond(200, `{"results":[{"trackId":1}]}`), "unexpected json shape", 1},
		{"result without trackId", respond(200, `{"resultCount":1,"results":[{"trackName":"x"}]}`), "result without trackId", 1},
		{"404 is not retried", respond(404, ``), "http 404", 1},
		{"500 until the retries run out", respond(500, ``), "http 500", 3},
		{"403 is retried like a rate limit", respond(403, ``), "http 403", 3},
		{"429 is retried", respond(429, ``), "http 429", 3},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var served atomic.Int32
			srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
				served.Add(1)
				tc.handler(w, r)
			})
			c, _ := testClient(srv.URL, 0, time.Second, time.Second)
			_, err := c.Search(context.Background(), "x", "us", "macSoftware")
			var fe *FetchError
			if !errors.As(err, &fe) || fe.Reason != tc.wantReason {
				t.Fatalf("err = %v, want FetchError %q", err, tc.wantReason)
			}
			if int(served.Load()) != tc.wantRequests {
				t.Fatalf("requests = %d, want %d", served.Load(), tc.wantRequests)
			}
		})
	}
}

func TestSearchRetrySucceeds(t *testing.T) {
	var n atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		switch n.Add(1) {
		case 1:
			w.WriteHeader(500)
		case 2:
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(429)
		default:
			fmt.Fprint(w, body(1))
		}
	})
	c, fc := testClient(srv.URL, 0, time.Second, 2*time.Second, 3*time.Second)
	if _, err := c.Search(context.Background(), "x", "us", "macSoftware"); err != nil {
		t.Fatal(err)
	}
	// 1 回目の待ちは Backoff[0]、2 回目は Retry-After (7 秒) が Backoff[1] (2 秒) より長いのでそちら。
	if want := []time.Duration{time.Second, 7 * time.Second}; !reflect.DeepEqual(fc.slept, want) {
		t.Fatalf("slept = %v, want %v", fc.slept, want)
	}
	attempts, counts := c.Stats()
	if attempts != 3 || !reflect.DeepEqual(counts, map[string]int{"500": 1, "429": 1, "200": 1}) {
		t.Fatalf("stats = %d %v", attempts, counts)
	}
}

func TestSearchRetryAfterIsCapped(t *testing.T) {
	var n atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			w.Header().Set("Retry-After", "100000")
			w.WriteHeader(429)
			return
		}
		fmt.Fprint(w, body(1))
	})
	c, fc := testClient(srv.URL, 0, time.Second)
	if _, err := c.Search(context.Background(), "x", "us", "macSoftware"); err != nil {
		t.Fatal(err)
	}
	if want := []time.Duration{maxRetryAfter}; !reflect.DeepEqual(fc.slept, want) {
		t.Fatalf("slept = %v, want %v", fc.slept, want)
	}
}

func TestSearchNetworkError(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c, _ := testClient(url, 0, time.Second, time.Second)
	_, err := c.Search(context.Background(), "x", "us", "macSoftware")
	var fe *FetchError
	if !errors.As(err, &fe) || fe.Reason != "network error" {
		t.Fatalf("err = %v, want FetchError network error", err)
	}
	if attempts, counts := c.Stats(); attempts != 3 || counts["network_error"] != 3 {
		t.Fatalf("stats = %d %v", attempts, counts)
	}
}

func TestSearchCanceledIsNotAFetchError(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body(1)) })
	c, _ := testClient(srv.URL, 0, time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := c.Search(ctx, "x", "us", "macSoftware")
	var fe *FetchError
	if !errors.Is(err, context.Canceled) || errors.As(err, &fe) {
		t.Fatalf("err = %v, want context.Canceled and not a FetchError", err)
	}
}

func TestPacingSerial(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body(1)) })
	c, fc := testClient(srv.URL, 3*time.Second)
	for range 3 {
		if _, err := c.Search(context.Background(), "x", "us", "macSoftware"); err != nil {
			t.Fatal(err)
		}
	}
	// 1 件目は待たず、2 件目と 3 件目の前に Interval だけ待つ。
	if want := []time.Duration{3 * time.Second, 3 * time.Second}; !reflect.DeepEqual(fc.slept, want) {
		t.Fatalf("slept = %v, want %v", fc.slept, want)
	}
}

func TestPacingConcurrent(t *testing.T) {
	srv := serve(t, func(w http.ResponseWriter, _ *http.Request) { fmt.Fprint(w, body(1)) })
	c, fc := testClient(srv.URL, 3*time.Second)
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := c.Search(context.Background(), "x", "us", "macSoftware"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	// 時計は待った分しか進まないので、request の開始が 3 秒より近づいていたら合計が 21 秒に届かない。
	if got, want := fc.total(), 7*3*time.Second; got != want {
		t.Fatalf("total wait = %v, want %v", got, want)
	}
}
