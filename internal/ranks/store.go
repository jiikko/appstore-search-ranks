package ranks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	StatusOK    = "ok"
	StatusError = "error"
)

type Observation struct {
	Country     string  `yaml:"country"`
	Entity      string  `yaml:"entity"`
	Status      string  `yaml:"status"`
	Reason      string  `yaml:"reason,omitempty"`
	ResultCount int     `yaml:"resultCount,omitempty"`
	TrackIDs    []int64 `yaml:"trackIds,flow,omitempty"`
}

type DayEntry struct {
	Date    string        `yaml:"date"`
	Term    string        `yaml:"term"`
	Results []Observation `yaml:"results"`
}

// 1 語 × 1 か月のファイル。日付 (YYYY-MM-DD) は呼び出し側が検証してから渡す。
func monthFilePath(dataDir, slug, date string) string {
	return filepath.Join(dataDir, slug, date[:4], date[5:7]+".yml")
}

// ReadMonth は月のファイルを厳密に読む。未知のキー・月の違う日付・昇順でない日付は error。
func ReadMonth(path string) ([]DayEntry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parseMonth(path, raw)
}

func parseMonth(path string, raw []byte) ([]DayEntry, error) {
	var entries []DayEntry
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&entries); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%s: empty file", path)
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("%s: no entries", path)
	}
	year := filepath.Base(filepath.Dir(path))
	month := strings.TrimSuffix(filepath.Base(path), ".yml")
	prev := ""
	for i, e := range entries {
		if _, err := time.Parse("2006-01-02", e.Date); err != nil {
			return nil, fmt.Errorf("%s: entry %d: date %q: %w", path, i, e.Date, err)
		}
		if e.Date[:4] != year || e.Date[5:7] != month {
			return nil, fmt.Errorf("%s: entry %d: date %s is not in %s-%s", path, i, e.Date, year, month)
		}
		if e.Date <= prev {
			return nil, fmt.Errorf("%s: entry %d: date %s does not come after %s", path, i, e.Date, prev)
		}
		prev = e.Date
	}
	return entries, nil
}

// dayIsComplete は、語の月ファイルにその日の分があり、terms.yml の国が全部 ok で揃っていれば true。
// ファイルが無い・読めない・その日の分が無い・国が足りない・error がある・語が違うときは false (取り直す)。
// 読めないファイルは、取り直した後の upsertDay が書かずに失敗として残す。
func dayIsComplete(dataDir string, t Term, date string) bool {
	entries, err := ReadMonth(monthFilePath(dataDir, t.Slug, date))
	if err != nil {
		return false
	}
	for _, e := range entries {
		if e.Date != date {
			continue
		}
		if e.Term != t.Term {
			return false
		}
		ok := map[string]bool{}
		for _, o := range e.Results {
			if o.Status == StatusOK && o.Entity == t.Entity {
				ok[o.Country] = true
			}
		}
		for _, c := range t.Countries {
			if !ok[c] {
				return false
			}
		}
		return true
	}
	return false
}

func marshalBlock(e DayEntry) ([]byte, error) {
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode([]DayEntry{e}); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// 各ブロックは列 0 の "- date: " で始まり、中身は必ずインデントされる (改行を含む語は引用か block scalar になる)。
func lastBlockStart(raw []byte) (int, error) {
	if i := bytes.LastIndex(raw, []byte("\n- date: ")); i >= 0 {
		return i + 1, nil
	}
	if bytes.HasPrefix(raw, []byte("- date: ")) {
		return 0, nil
	}
	return 0, fmt.Errorf("no block starts with \"- date: \"")
}

// upsertDay は月のファイルの末尾に 1 日分のブロックを足す。既存のバイト列は書き換えない。
// 同じ日付が最後にあれば、そのブロックだけを置き換える。それより古い日付・読めない既存のファイルは、書かずに error。
// 書いたあとの内容を読み直して、足したブロックが元の値と等しいことを確かめてから rename する。
func upsertDay(dataDir, slug string, e DayEntry) error {
	path := monthFilePath(dataDir, slug, e.Date)
	block, err := marshalBlock(e)
	if err != nil {
		return err
	}
	var next []byte
	old, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		next = block
	case err != nil:
		return err
	default:
		entries, err := parseMonth(path, old)
		if err != nil {
			return fmt.Errorf("refusing to overwrite an unreadable file: %w", err)
		}
		last := entries[len(entries)-1].Date
		switch {
		case e.Date < last:
			return fmt.Errorf("%s: date %s is older than the last entry %s", path, e.Date, last)
		case e.Date == last:
			start, err := lastBlockStart(old)
			if err != nil {
				return fmt.Errorf("%s: %w", path, err)
			}
			next = append(append([]byte{}, old[:start]...), block...)
		default:
			next = append(append([]byte{}, old...), block...)
		}
	}

	written, err := parseMonth(path, next)
	if err != nil {
		return fmt.Errorf("the new content does not read back: %w", err)
	}
	if got := written[len(written)-1]; !reflect.DeepEqual(got, e) {
		return fmt.Errorf("%s: the new block reads back as %+v, want %+v", path, got, e)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return writeFileAtomic(path, next)
}

func writeFileAtomic(path string, body []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(body); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		os.Remove(tmpName)
		return err
	}
	return nil
}

type RunError struct {
	Slug    string `json:"slug"`
	Country string `json:"country,omitempty"`
	Entity  string `json:"entity,omitempty"`
	Reason  string `json:"reason"`
}

type RunRecord struct {
	Date         string         `json:"date"`
	StartedAt    string         `json:"startedAt"`
	ElapsedSec   float64        `json:"elapsedSec"`
	Observations int            `json:"observations"`
	Skipped      int            `json:"skipped"`
	Attempts     int            `json:"attempts"`
	HTTP         map[string]int `json:"http"`
	Errors       []RunError     `json:"errors"`
}

func appendRun(path string, r RunRecord) error {
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return fmt.Errorf("%s: %w", path, err)
	}
	return f.Close()
}
