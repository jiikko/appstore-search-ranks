package ranks

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

const (
	StatusOK    = "ok"
	StatusError = "error"
)

type Observation struct {
	Country     string  `json:"country"`
	Entity      string  `json:"entity"`
	Status      string  `json:"status"`
	Reason      string  `json:"reason,omitempty"`
	ResultCount int     `json:"resultCount,omitempty"`
	TrackIDs    []int64 `json:"trackIds,omitempty"`
}

type TermFile struct {
	Date    string        `json:"date"`
	Term    string        `json:"term"`
	Results []Observation `json:"results"`
}

// 日付 (YYYY-MM-DD) は呼び出し側が検証してから渡す。
func termFilePath(dataDir, slug, date string) string {
	return filepath.Join(dataDir, slug, date[:4], date[5:7], date+".json")
}

// 同じ日付で書き直すと上書きする。途中で落ちても、書きかけのファイルが残らない。
func writeTermFile(dataDir, slug string, f TermFile) error {
	path := termFilePath(dataDir, slug, f.Date)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(body, '\n'))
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
	Country string `json:"country"`
	Entity  string `json:"entity"`
	Reason  string `json:"reason"`
}

type RunRecord struct {
	Date         string         `json:"date"`
	StartedAt    string         `json:"startedAt"`
	ElapsedSec   float64        `json:"elapsedSec"`
	Observations int            `json:"observations"`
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
