package ranks

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func entry(date, term string, ids ...int64) DayEntry {
	return DayEntry{Date: date, Term: term, Results: []Observation{
		{Country: "jp", Entity: "macSoftware", Status: StatusOK, ResultCount: len(ids), TrackIDs: ids},
		{Country: "us", Entity: "macSoftware", Status: StatusError, Reason: "http 500"},
	}}
}

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestUpsertAppendsWithoutTouchingOldBytes(t *testing.T) {
	dir := t.TempDir()
	path := monthFilePath(dir, "alpha", "2026-12-01")
	var before []byte
	for i, date := range []string{"2026-12-01", "2026-12-02", "2026-12-09"} {
		if err := upsertDay(dir, "alpha", entry(date, "alpha", int64(i+1), 7)); err != nil {
			t.Fatal(err)
		}
		after := readFile(t, path)
		if !bytes.HasPrefix(after, before) || len(after) <= len(before) {
			t.Fatalf("after %s the file must keep every old byte and only grow:\n%s", date, after)
		}
		before = after
	}
	entries, err := ReadMonth(path)
	if err != nil || len(entries) != 3 || entries[2].Date != "2026-12-09" {
		t.Fatalf("entries = %+v, err = %v", entries, err)
	}
}

func TestUpsertSameDateReplacesOnlyTheLastBlock(t *testing.T) {
	dir := t.TempDir()
	path := monthFilePath(dir, "alpha", "2026-12-01")
	// 3 日分を書く。2 日分だと、最初の区切りと最後の区切りが同じ位置になり、どちらで切っても通ってしまう。
	days := []DayEntry{entry("2026-12-01", "alpha", 1), entry("2026-12-02", "alpha", 2), entry("2026-12-03", "alpha", 3)}
	for _, e := range days {
		if err := upsertDay(dir, "alpha", e); err != nil {
			t.Fatal(err)
		}
	}
	raw := readFile(t, path)
	beforeLastDay := raw[:bytes.LastIndex(raw, []byte("\n- date: "))+1]
	replaced := entry("2026-12-03", "alpha", 99, 98)
	if err := upsertDay(dir, "alpha", replaced); err != nil {
		t.Fatal(err)
	}
	entries, err := ReadMonth(path)
	if err != nil || !reflect.DeepEqual(entries, []DayEntry{days[0], days[1], replaced}) {
		t.Fatalf("entries = %+v, err = %v", entries, err)
	}
	if !bytes.HasPrefix(readFile(t, path), beforeLastDay) {
		t.Fatal("the bytes before the last day changed")
	}
}

func TestUpsertRefusesAnOlderDate(t *testing.T) {
	dir := t.TempDir()
	path := monthFilePath(dir, "alpha", "2026-12-05")
	if err := upsertDay(dir, "alpha", entry("2026-12-05", "alpha", 1)); err != nil {
		t.Fatal(err)
	}
	before := readFile(t, path)
	err := upsertDay(dir, "alpha", entry("2026-12-03", "alpha", 2))
	// パスに "older" を含むことがある (/var/folders/...) ので、理由の文全体で照合する。
	if err == nil || !strings.Contains(err.Error(), "is older than the last entry") {
		t.Fatalf("err = %v, want an older-date error", err)
	}
	if !bytes.Equal(readFile(t, path), before) {
		t.Fatal("the file changed")
	}
}

func TestUpsertRefusesAnUnreadableFileAndLeavesItAlone(t *testing.T) {
	cases := map[string]string{
		"not yaml":               "- date: [unterminated\n",
		"unknown key":            "- date: \"2026-12-01\"\n  term: x\n  surprise: 1\n  results: []\n",
		"entry of another month": "- date: \"2026-11-30\"\n  term: x\n  results: []\n",
		"dates out of order":     "- date: \"2026-12-02\"\n  term: x\n  results: []\n- date: \"2026-12-01\"\n  term: x\n  results: []\n",
		"empty":                  "",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := monthFilePath(dir, "alpha", "2026-12-01")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
			err := upsertDay(dir, "alpha", entry("2026-12-09", "alpha", 1))
			if err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
				t.Fatalf("err = %v, want a refusal", err)
			}
			if string(readFile(t, path)) != content {
				t.Fatal("the unreadable file was modified")
			}
		})
	}
}

func TestUpsertStartsANewFileEachMonth(t *testing.T) {
	dir := t.TempDir()
	for _, date := range []string{"2026-12-31", "2027-01-01"} {
		if err := upsertDay(dir, "alpha", entry(date, "alpha", 1)); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"alpha/2026/12.yml", "alpha/2027/01.yml"} {
		if entries, err := ReadMonth(filepath.Join(dir, p)); err != nil || len(entries) != 1 {
			t.Fatalf("%s: %+v %v", p, entries, err)
		}
	}
}

// 語は利用者が書く。YAML が別の型や構造に読み替える文字列でも、そのまま往復し、ブロックの境界を壊さない。
func TestUpsertRoundTripsAwkwardTerms(t *testing.T) {
	terms := []string{
		"no", "on", "yes", "null", "~", "1e3", "0x1F", "2026-12-03", "a: b", "#tag", "- x", "[x]", "{x}", "'quoted'",
		"動画 再生", "  spaced  ", "line1\n- date: \"2026-12-02\"\n  term: fake",
	}
	for _, term := range terms {
		t.Run(term, func(t *testing.T) {
			dir := t.TempDir()
			path := monthFilePath(dir, "alpha", "2026-12-01")
			for _, date := range []string{"2026-12-01", "2026-12-02", "2026-12-02"} {
				if err := upsertDay(dir, "alpha", entry(date, term, 5)); err != nil {
					t.Fatalf("%s: %v", date, err)
				}
			}
			entries, err := ReadMonth(path)
			if err != nil || len(entries) != 2 {
				t.Fatalf("entries = %d, err = %v\n%s", len(entries), err, readFile(t, path))
			}
			for _, e := range entries {
				if e.Term != term {
					t.Fatalf("term = %q, want %q", e.Term, term)
				}
			}
		})
	}
}

func TestReadMonthRejectsUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alpha", "2026", "12.yml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("- date: \"2026-12-01\"\n  term: x\n  resultz: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadMonth(path); err == nil {
		t.Fatal("want an error")
	}
}

// 1 語の月ファイルが読めなくても、ほかの語は書き、失敗を run の Errors に残す。
func TestRunReportsAnUnreadableMonthFileAndWritesTheOthers(t *testing.T) {
	opt := baseOptions(t, termServer(t), twoTerms())
	bad := monthFilePath(opt.DataDir, "alpha", opt.Date)
	if err := os.MkdirAll(filepath.Dir(bad), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("not: [valid\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec, err := Run(context.Background(), opt)
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.Errors) != 1 || rec.Errors[0].Slug != "alpha" || !strings.HasPrefix(rec.Errors[0].Reason, "store:") {
		t.Fatalf("errors = %+v", rec.Errors)
	}
	if string(readFile(t, bad)) != "not: [valid\n" {
		t.Fatal("the unreadable file was modified")
	}
	if got := readTermFile(t, opt, "beta"); got.Results[0].Status != StatusOK {
		t.Fatalf("beta = %+v", got)
	}
	if runs := readRuns(t, opt); len(runs) != 1 || len(runs[0].Errors) != 1 {
		t.Fatalf("runs = %+v", runs)
	}
}

// repo の data/ そのものを検査する。壊れたファイルを commit すると、CI がここで落とす。
func TestRepoDataIsReadable(t *testing.T) {
	files, err := filepath.Glob("../../data/*/*/*.yml")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no data files found under data/*/*/*.yml")
	}
	for _, f := range files {
		entries, err := ReadMonth(f)
		if err != nil {
			t.Errorf("%v", err)
			continue
		}
		for _, e := range entries {
			if e.Term == "" || len(e.Results) == 0 {
				t.Errorf("%s: %s: empty term or results", f, e.Date)
			}
			for _, o := range e.Results {
				if o.Status == StatusOK && len(o.TrackIDs) == 0 {
					t.Errorf("%s: %s: an ok observation without trackIds", f, e.Date)
				}
				if o.Status != StatusOK && o.Status != StatusError {
					t.Errorf("%s: %s: unknown status %q", f, e.Date, o.Status)
				}
			}
		}
	}
}
