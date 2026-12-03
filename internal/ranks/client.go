package ranks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

const (
	searchLimit   = 50
	maxBodyBytes  = 8 << 20
	maxRetryAfter = 120 * time.Second
)

type SearchResult struct {
	ResultCount int
	TrackIDs    []int64
}

// FetchError は、再試行を尽くしても観測できなかったことを表す。
type FetchError struct{ Reason string }

func (e *FetchError) Error() string { return e.Reason }

type Client struct {
	BaseURL string
	HTTP    *http.Client
	// 連続する 2 つの request の開始の間に空ける最小の間隔 (Apple の目安は 1 分あたり約 20 回)。
	Interval time.Duration
	// 429・403・5xx・通信の失敗のあとに、再試行の前に待つ時間。要素の数が再試行の上限。
	Backoff []time.Duration
	Sleep   func(context.Context, time.Duration) error
	Now     func() time.Time

	paceMu sync.Mutex
	last   time.Time

	statsMu  sync.Mutex
	attempts int
	httpSeen map[string]int
}

func NewClient(baseURL string, interval time.Duration, backoff []time.Duration) *Client {
	return &Client{
		BaseURL:  baseURL,
		HTTP:     &http.Client{Timeout: 30 * time.Second},
		Interval: interval,
		Backoff:  backoff,
		Sleep:    sleepContext,
		Now:      time.Now,
		httpSeen: map[string]int{},
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Stats は、これまでの request の回数と、HTTP ステータスごとの回数 (通信の失敗は "network_error")。
func (c *Client) Stats() (attempts int, httpCounts map[string]int) {
	c.statsMu.Lock()
	defer c.statsMu.Unlock()
	counts := make(map[string]int, len(c.httpSeen))
	for k, v := range c.httpSeen {
		counts[k] = v
	}
	return c.attempts, counts
}

func (c *Client) record(key string) {
	c.statsMu.Lock()
	defer c.statsMu.Unlock()
	c.attempts++
	c.httpSeen[key]++
}

// 待つ間も排他を持つので、並列に呼んでも request の開始は Interval より近づかない。
func (c *Client) pace(ctx context.Context) error {
	c.paceMu.Lock()
	defer c.paceMu.Unlock()
	if !c.last.IsZero() {
		if wait := c.Interval - c.Now().Sub(c.last); wait > 0 {
			if err := c.Sleep(ctx, wait); err != nil {
				return err
			}
		}
	}
	c.last = c.Now()
	return nil
}

func (c *Client) searchURL(term, country, entity string) string {
	q := url.Values{}
	q.Set("term", term)
	q.Set("country", country)
	q.Set("entity", entity)
	q.Set("limit", strconv.Itoa(searchLimit))
	return c.BaseURL + "?" + q.Encode()
}

type outcome struct {
	res        SearchResult
	reason     string // 空なら成功
	retryable  bool
	retryAfter time.Duration
}

// Search は、取れなかったときに *FetchError を返す。ctx の取り消しは ctx のエラーをそのまま返す。
func (c *Client) Search(ctx context.Context, term, country, entity string) (SearchResult, error) {
	u := c.searchURL(term, country, entity)
	for attempt := 0; ; attempt++ {
		if err := c.pace(ctx); err != nil {
			return SearchResult{}, err
		}
		o := c.once(ctx, u)
		if o.reason == "" {
			return o.res, nil
		}
		if err := ctx.Err(); err != nil {
			return SearchResult{}, err
		}
		if !o.retryable || attempt >= len(c.Backoff) {
			return SearchResult{}, &FetchError{Reason: o.reason}
		}
		if err := c.Sleep(ctx, max(c.Backoff[attempt], o.retryAfter)); err != nil {
			return SearchResult{}, err
		}
	}
}

func (c *Client) once(ctx context.Context, u string) outcome {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return outcome{reason: "bad request: " + err.Error()}
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		c.record("network_error")
		return outcome{reason: "network error", retryable: true}
	}
	defer resp.Body.Close()
	c.record(strconv.Itoa(resp.StatusCode))

	switch {
	case resp.StatusCode == http.StatusOK:
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
		if err != nil {
			return outcome{reason: "read body failed", retryable: true}
		}
		res, reason := parseSearch(body)
		return outcome{res: res, reason: reason}
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusForbidden || resp.StatusCode >= 500:
		return outcome{
			reason:     fmt.Sprintf("http %d", resp.StatusCode),
			retryable:  true,
			retryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
		}
	default:
		return outcome{reason: fmt.Sprintf("http %d", resp.StatusCode)}
	}
}

func parseRetryAfter(v string) time.Duration {
	secs, err := strconv.Atoi(v)
	if err != nil || secs <= 0 {
		return 0
	}
	d := time.Duration(secs) * time.Second
	if d > maxRetryAfter {
		return maxRetryAfter
	}
	return d
}

// 保存するのは trackId の並びだけ。応答の他の項目 (名前・画像の URL・説明) は読まない。
func parseSearch(body []byte) (SearchResult, string) {
	var raw struct {
		ResultCount *int `json:"resultCount"`
		Results     *[]struct {
			TrackID int64 `json:"trackId"`
		} `json:"results"`
	}
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(&raw); err != nil {
		return SearchResult{}, "invalid json"
	}
	if raw.ResultCount == nil || raw.Results == nil {
		return SearchResult{}, "unexpected json shape"
	}
	if *raw.ResultCount < 1 || len(*raw.Results) < 1 {
		return SearchResult{}, "no results"
	}
	ids := make([]int64, 0, len(*raw.Results))
	for _, r := range *raw.Results {
		if r.TrackID <= 0 {
			return SearchResult{}, "result without trackId"
		}
		ids = append(ids, r.TrackID)
	}
	return SearchResult{ResultCount: *raw.ResultCount, TrackIDs: ids}, ""
}
