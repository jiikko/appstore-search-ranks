package ranks

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func validTerm() Term {
	return Term{Term: "video player", Slug: "video-player", Countries: []string{"jp", "us"}, Entity: "macSoftware"}
}

func TestValidateTerms(t *testing.T) {
	with := func(mutate func(*Term)) []Term {
		tm := validTerm()
		mutate(&tm)
		return []Term{tm}
	}
	tests := []struct {
		name    string
		terms   []Term
		wantErr string // 空なら成功
	}{
		{"valid", []Term{validTerm()}, ""},
		{"empty list", nil, "terms is empty"},
		{"empty term", with(func(t *Term) { t.Term = "" }), "term is empty"},
		{"slug with a slash", with(func(t *Term) { t.Slug = "../evil" }), "slug"},
		{"slug with uppercase", with(func(t *Term) { t.Slug = "Video" }), "slug"},
		{"slug with a space", with(func(t *Term) { t.Slug = "video player" }), "slug"},
		{"slug with a double hyphen", with(func(t *Term) { t.Slug = "video--player" }), "slug"},
		{"empty slug", with(func(t *Term) { t.Slug = "" }), "slug"},
		{"no countries", with(func(t *Term) { t.Countries = nil }), "countries is empty"},
		{"bad country", with(func(t *Term) { t.Countries = []string{"JP"} }), "country"},
		{"country twice", with(func(t *Term) { t.Countries = []string{"jp", "jp"} }), "listed twice"},
		{"bad entity", with(func(t *Term) { t.Entity = "mac&Software" }), "entity"},
		{"empty entity", with(func(t *Term) { t.Entity = "" }), "entity"},
		{"expect without a positive id", with(func(t *Term) { t.Expect = &Expect{} }), "expect.trackId"},
		{"same slug twice", []Term{validTerm(), {Term: "other", Slug: "video-player", Countries: []string{"us"}, Entity: "macSoftware"}}, "already used"},
		{"same term and entity twice", []Term{validTerm(), {Term: "video player", Slug: "video-player-2", Countries: []string{"us"}, Entity: "macSoftware"}}, "same term and entity"},
		{"same term in another entity", []Term{validTerm(), {Term: "video player", Slug: "video-player-ios", Countries: []string{"us"}, Entity: "software"}}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateTerms(tc.terms)
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoadTermsRejectsUnknownKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "terms.json")
	// "countrys" の綴りの誤り。無視すると countries が空として落ちるので、別の理由で通らないよう countries も書く。
	raw := `{"terms":[{"term":"a","slug":"a","countries":["us"],"countrys":["jp"],"entity":"macSoftware"}]}`
	if err := os.WriteFile(path, []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTerms(path); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("err = %v, want an unknown field error", err)
	}
}

// repo の terms.json そのものを検査する。語を足したときに、CI がここで落とす。
func TestRepoTermsAreValidAndSelfChecked(t *testing.T) {
	terms, err := LoadTerms("../../terms.json")
	if err != nil {
		t.Fatal(err)
	}
	selfChecked := 0
	for _, tm := range terms {
		if tm.Expect != nil {
			selfChecked++
		}
	}
	if selfChecked == 0 {
		t.Fatal("terms.json needs at least one term with expect (the self-check)")
	}
}
