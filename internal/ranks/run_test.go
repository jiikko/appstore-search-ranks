package ranks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// idsFor は、(語, 国) ごとに別の trackId を返す。語の並びと国の並びが入れ替わっても取り違えが見える。
func idsFor(term, country string) []int64 {
	base := int64(len(term)*1000) + int64(country[0])
	return []int64{base, base + 1, base + 2}
}

func termServer(t *testing.T, failTerms ...string) *Client {
	t.Helper()
	srv := serve(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if slices.Contains(failTerms, q.Get("term")) {
			w.WriteHeader(500)
			return
		}
		fmt.Fprint(w, body(idsFor(q.Get("term"), q.Get("country"))...))
	})
	c, _ := testClient(srv.URL, 0, time.Second)
	return c
}

func baseOptions(t *testing.T, c *Client, terms []Term) Options {
	t.Helper()
	dir := t.TempDir()
	return Options{
		Terms:       terms,
		DataDir:     filepath.Join(dir, "data"),
		RunsPath:    filepath.Join(dir, "runs.jsonl"),
		Date:        "2026-12-07",
		Client:      c,
		Concurrency: 1,
		Log:         io.Discard,
		Now:         time.Now,
	}
}

func twoTerms() []Term {
	return []Term{
		{Term: "alpha", Slug: "alpha", Countries: []string{"us", "jp"}, Entity: "macSoftware"},
		{Term: "beta term", Slug: "beta", Countries: []string{"us"}, Entity: "macSoftware"},
	}
}

func readLastDay(t *testing.T, opt Options, slug string) DayEntry {
	t.Helper()
	entries, err := ReadMonth(filepath.Join(opt.DataDir, slug, "2026", "12.yml"))
	if err != nil {
		t.Fatal(err)
	}
	return entries[len(entries)-1]
}

func readRuns(t *testing.T, opt Options) []RunRecord {
	t.Helper()
	raw, err := os.ReadFile(opt.RunsPath)
	if err != nil {
		t.Fatal(err)
	}
	var recs []RunRecord
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var r RunRecord
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		recs = append(recs, r)
	}
	return recs
}

func TestRunWritesLayoutAndRunRecord(t *testing.T) {
	opt := baseOptions(t, termServer(t), twoTerms())
	rec, err := Run(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Errors) != 0 || rec.Observations != 3 {
		t.Fatalf("rec = %+v", rec)
	}

	alpha := readLastDay(t, opt, "alpha")
	if alpha.Date != "2026-12-07" || alpha.Term != "alpha" {
		t.Fatalf("alpha = %+v", alpha)
	}
	// 国は入力の順 (us, jp) によらず、アルファベット順に書く。
	var order []string
	for _, o := range alpha.Results {
		order = append(order, o.Country)
		if o.Status != StatusOK || !reflect.DeepEqual(o.TrackIDs, idsFor("alpha", o.Country)) {
			t.Fatalf("observation = %+v", o)
		}
	}
	if !reflect.DeepEqual(order, []string{"jp", "us"}) {
		t.Fatalf("country order = %v", order)
	}
	beta := readLastDay(t, opt, "beta")
	if len(beta.Results) != 1 || beta.Term != "beta term" {
		t.Fatalf("beta = %+v", beta)
	}

	runs := readRuns(t, opt)
	if len(runs) != 1 || runs[0].Attempts != 3 || !reflect.DeepEqual(runs[0].HTTP, map[string]int{"200": 3}) {
		t.Fatalf("runs = %+v", runs)
	}
	raw, _ := os.ReadFile(opt.RunsPath)
	if !strings.Contains(string(raw), `"errors":[]`) {
		t.Fatalf("errors must be an empty array, got %s", raw)
	}
}

func TestRunStoresOnlyTrackIDs(t *testing.T) {
	opt := baseOptions(t, termServer(t), twoTerms())
	if _, err := Run(context.Background(), opt); err != nil {
		t.Fatal(err)
	}
	checked := 0
	err := filepath.WalkDir(filepath.Dir(opt.RunsPath), func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		checked++
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, banned := range []string{"SECRET", "example.com", "artwork", "trackName", "artistName", "description"} {
			if strings.Contains(string(raw), banned) {
				t.Errorf("%s contains %q", path, banned)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked != 3 { // alpha・beta・runs.jsonl
		t.Fatalf("checked %d files, want 3", checked)
	}
	var entries []map[string]any
	raw, _ := os.ReadFile(filepath.Join(opt.DataDir, "alpha", "2026", "12.yml"))
	if err := yaml.Unmarshal(raw, &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || len(entries[0]) != 3 {
		t.Fatalf("entries = %v, want one entry with date/term/results only", entries)
	}
}

func TestRunSelfCheck(t *testing.T) {
	terms := twoTerms()
	terms[0].Expect = &Expect{TrackID: idsFor("alpha", "jp")[1]}
	opt := baseOptions(t, termServer(t), terms)
	rec, err := Run(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	// jp の一覧には期待する trackId があるが、us の一覧 (別の id) には無い。
	if len(rec.Errors) != 1 || rec.Errors[0].Country != "us" ||
		!strings.HasPrefix(rec.Errors[0].Reason, "self-check:") {
		t.Fatalf("errors = %+v", rec.Errors)
	}
	for _, o := range readLastDay(t, opt, "alpha").Results {
		if o.Country == "us" && (o.Status != StatusError || len(o.TrackIDs) != 0) {
			t.Fatalf("a failed self-check must not store the list: %+v", o)
		}
		if o.Country == "jp" && o.Status != StatusOK {
			t.Fatalf("jp = %+v", o)
		}
	}
}

func TestRunPartialErrorStillWritesTheRest(t *testing.T) {
	opt := baseOptions(t, termServer(t, "beta term"), twoTerms())
	rec, err := Run(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	want := []RunError{{Slug: "beta", Country: "us", Entity: "macSoftware", Reason: "http 500"}}
	if !reflect.DeepEqual(rec.Errors, want) {
		t.Fatalf("errors = %+v", rec.Errors)
	}
	if got := readLastDay(t, opt, "alpha").Results; len(got) != 2 || got[0].Status != StatusOK {
		t.Fatalf("alpha = %+v", got)
	}
	if got := readLastDay(t, opt, "beta").Results; got[0].Status != StatusError || got[0].Reason != "http 500" {
		t.Fatalf("beta = %+v", got)
	}
	if runs := readRuns(t, opt); len(runs) != 1 || len(runs[0].Errors) != 1 {
		t.Fatalf("runs = %+v", runs)
	}
}

func TestRunSameDateReplacesTheEntryAndAppendsRuns(t *testing.T) {
	first := baseOptions(t, termServer(t), twoTerms())
	if _, err := Run(context.Background(), first); err != nil {
		t.Fatal(err)
	}
	second := first
	second.Client = termServer(t, "alpha")
	second.Force = true // 揃っている語もとばさずに取り直し、置き換えを見る
	if _, err := Run(context.Background(), second); err != nil {
		t.Fatal(err)
	}
	if got := readLastDay(t, first, "alpha").Results[0]; got.Status != StatusError {
		t.Fatalf("the second run must replace the day's entry: %+v", got)
	}
	if entries, err := ReadMonth(filepath.Join(first.DataDir, "alpha", "2026", "12.yml")); err != nil || len(entries) != 1 {
		t.Fatalf("the same date must stay a single entry: %v %v", entries, err)
	}
	if runs := readRuns(t, first); len(runs) != 2 {
		t.Fatalf("runs = %d, want 2", len(runs))
	}
	leftovers, _ := filepath.Glob(filepath.Join(first.DataDir, "*", "*", ".tmp-*"))
	if len(leftovers) != 0 {
		t.Fatalf("temporary files left: %v", leftovers)
	}
}

func TestRunInterruptedWritesNothing(t *testing.T) {
	opt := baseOptions(t, termServer(t), twoTerms())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Run(ctx, opt); err == nil {
		t.Fatal("want an error")
	}
	for _, p := range []string{opt.DataDir, opt.RunsPath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("%s must not exist after an interrupted run (err=%v)", p, err)
		}
	}
}

func TestRunConcurrencyGivesTheSameFiles(t *testing.T) {
	var terms []Term
	for i := range 6 {
		terms = append(terms, Term{
			Term: fmt.Sprintf("term %d", i), Slug: fmt.Sprintf("term-%d", i),
			Countries: []string{"jp", "us"}, Entity: "macSoftware",
		})
	}
	serial := baseOptions(t, termServer(t), terms)
	parallel := baseOptions(t, termServer(t), terms)
	parallel.Concurrency = 4
	for _, opt := range []Options{serial, parallel} {
		if _, err := Run(context.Background(), opt); err != nil {
			t.Fatal(err)
		}
	}
	for _, tm := range terms {
		a := readLastDay(t, serial, tm.Slug)
		b := readLastDay(t, parallel, tm.Slug)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("%s differs: %+v vs %+v", tm.Slug, a, b)
		}
	}
}

func TestRunRejectsBadInput(t *testing.T) {
	good := baseOptions(t, termServer(t), twoTerms())
	tests := map[string]func(*Options){
		"bad date":         func(o *Options) { o.Date = "2026-13-40" },
		"date with slash":  func(o *Options) { o.Date = "2026/12/07" },
		"zero concurrency": func(o *Options) { o.Concurrency = 0 },
		"no terms":         func(o *Options) { o.Terms = nil },
	}
	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			opt := good
			mutate(&opt)
			if _, err := Run(context.Background(), opt); err == nil {
				t.Fatal("want an error")
			}
		})
	}
}
