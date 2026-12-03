package ranks

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

// countingServer は termServer と同じ応答を返し、request の数を数える。failTerms の語には 500 を返す。
func countingServer(t *testing.T, failTerms ...string) (*Client, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		q := r.URL.Query()
		if slices.Contains(failTerms, q.Get("term")) {
			w.WriteHeader(500)
			return
		}
		fmt.Fprint(w, body(idsFor(q.Get("term"), q.Get("country"))...))
	})
	c, _ := testClient(srv.URL, 0, time.Second)
	return c, &n
}

func TestRunSkipsTermsThatAlreadyHaveTheDay(t *testing.T) {
	c, _ := countingServer(t)
	opt := baseOptions(t, c, twoTerms())
	if _, err := Run(context.Background(), opt); err != nil {
		t.Fatal(err)
	}
	alphaBefore := readFile(t, monthFilePath(opt.DataDir, "alpha", opt.Date))

	again, n := countingServer(t)
	opt.Client = again
	rec, err := Run(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	if n.Load() != 0 || rec.Skipped != 2 || len(rec.Errors) != 0 {
		t.Fatalf("requests = %d, rec = %+v; want no requests and 2 skipped", n.Load(), rec)
	}
	if !bytes.Equal(readFile(t, monthFilePath(opt.DataDir, "alpha", opt.Date)), alphaBefore) {
		t.Fatal("a skipped term's file changed")
	}
	if runs := readRuns(t, opt); len(runs) != 1 {
		t.Fatalf("runs = %d, want 1 (a run that fetched nothing is not recorded)", len(runs))
	}
}

func TestRunRefetchesOnlyTermsWithAnErrorThatDay(t *testing.T) {
	c, _ := countingServer(t, "beta term")
	opt := baseOptions(t, c, twoTerms())
	if _, err := Run(context.Background(), opt); err != nil {
		t.Fatal(err)
	}

	healthy, n := countingServer(t)
	opt.Client = healthy
	rec, err := Run(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	// alpha (jp・us とも ok) はとばし、beta (us が error) だけを 1 件引く。
	if n.Load() != 1 || rec.Skipped != 1 || rec.Observations != 1 || len(rec.Errors) != 0 {
		t.Fatalf("requests = %d, rec = %+v", n.Load(), rec)
	}
	if got := readLastDay(t, opt, "beta"); got.Results[0].Status != StatusOK {
		t.Fatalf("beta = %+v", got)
	}
	if runs := readRuns(t, opt); len(runs) != 2 || runs[1].Skipped != 1 {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestRunRefetchesWhenACountryIsMissing(t *testing.T) {
	c, _ := countingServer(t)
	terms := []Term{{Term: "alpha", Slug: "alpha", Countries: []string{"us"}, Entity: "macSoftware"}}
	opt := baseOptions(t, c, terms)
	if _, err := Run(context.Background(), opt); err != nil {
		t.Fatal(err)
	}

	again, n := countingServer(t)
	opt.Client = again
	opt.Terms = []Term{{Term: "alpha", Slug: "alpha", Countries: []string{"us", "jp"}, Entity: "macSoftware"}}
	rec, err := Run(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	if n.Load() != 2 || rec.Skipped != 0 {
		t.Fatalf("requests = %d, rec = %+v; want both countries fetched again", n.Load(), rec)
	}
	if got := readLastDay(t, opt, "alpha"); len(got.Results) != 2 {
		t.Fatalf("alpha = %+v", got)
	}
}

func TestRunForceFetchesEvenWhenComplete(t *testing.T) {
	c, _ := countingServer(t)
	opt := baseOptions(t, c, twoTerms())
	if _, err := Run(context.Background(), opt); err != nil {
		t.Fatal(err)
	}
	again, n := countingServer(t)
	opt.Client = again
	opt.Force = true
	rec, err := Run(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	if n.Load() != 3 || rec.Skipped != 0 {
		t.Fatalf("requests = %d, rec = %+v", n.Load(), rec)
	}
}

func TestDayIsCompleteIsFalseForAnUnreadableFile(t *testing.T) {
	dir := t.TempDir()
	tm := Term{Term: "alpha", Slug: "alpha", Countries: []string{"us"}, Entity: "macSoftware"}
	path := monthFilePath(dir, "alpha", "2026-12-07")
	if err := os.MkdirAll(path[:len(path)-len("/12.yml")], 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not: [valid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if dayIsComplete(dir, tm, "2026-12-07") {
		t.Fatal("an unreadable file must not count as complete")
	}
}
