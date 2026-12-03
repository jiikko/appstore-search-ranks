package ranks

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"

	"gopkg.in/yaml.v3"
)

type Expect struct {
	TrackID int64 `yaml:"trackId"`
}

type Term struct {
	Term      string   `yaml:"term"`
	Slug      string   `yaml:"slug"`
	Countries []string `yaml:"countries"`
	Entity    string   `yaml:"entity"`
	Note      string   `yaml:"note,omitempty"`
	Expect    *Expect  `yaml:"expect,omitempty"`
}

var (
	slugRe    = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	countryRe = regexp.MustCompile(`^[a-z]{2}$`)
	entityRe  = regexp.MustCompile(`^[A-Za-z]+$`)
)

// 未知のキーは失敗にする (キーの綴りの誤りで、項目が黙って無視されるのを防ぐ)。
func LoadTerms(path string) ([]Term, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	var terms []Term
	if err := dec.Decode(&terms); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := ValidateTerms(terms); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return terms, nil
}

// 語が 0 件の一覧は失敗にする (何も取らずに成功した run を作らない)。
func ValidateTerms(terms []Term) error {
	if len(terms) == 0 {
		return fmt.Errorf("terms is empty")
	}
	slugs := map[string]string{}
	keys := map[string]string{}
	for i, t := range terms {
		who := fmt.Sprintf("terms[%d] (%q)", i, t.Term)
		if t.Term == "" {
			return fmt.Errorf("%s: term is empty", who)
		}
		if !slugRe.MatchString(t.Slug) {
			return fmt.Errorf("%s: slug %q must be lowercase letters, digits and hyphens", who, t.Slug)
		}
		if prev, ok := slugs[t.Slug]; ok {
			return fmt.Errorf("%s: slug %q is already used by %s", who, t.Slug, prev)
		}
		slugs[t.Slug] = who
		if !entityRe.MatchString(t.Entity) {
			return fmt.Errorf("%s: entity %q must be letters only", who, t.Entity)
		}
		key := t.Entity + "\x00" + t.Term
		if prev, ok := keys[key]; ok {
			return fmt.Errorf("%s: same term and entity as %s", who, prev)
		}
		keys[key] = who
		if len(t.Countries) == 0 {
			return fmt.Errorf("%s: countries is empty", who)
		}
		seen := map[string]bool{}
		for _, c := range t.Countries {
			if !countryRe.MatchString(c) {
				return fmt.Errorf("%s: country %q must be two lowercase letters", who, c)
			}
			if seen[c] {
				return fmt.Errorf("%s: country %q is listed twice", who, c)
			}
			seen[c] = true
		}
		if t.Expect != nil && t.Expect.TrackID <= 0 {
			return fmt.Errorf("%s: expect.trackId must be positive", who)
		}
	}
	return nil
}
