package ranks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"slices"
	"sort"
	"sync"
	"time"
)

type Options struct {
	Terms       []Term
	DataDir     string
	RunsPath    string
	Date        string // YYYY-MM-DD (JST)
	Client      *Client
	Concurrency int
	Log         io.Writer
	Now         func() time.Time
	// Force は、その日の分が既に揃っている語も取り直す。
	Force bool
}

type job struct{ term, country int }

// 一部が error でも、取れた観測は書き、error を返さない。取れなかった観測や、書けなかった語は、返す RunRecord の Errors で見る。
// 取り消されたら、何も書かずに error を返す。
// その日の分が既に揃っている語は引かない (Force で取り直す)。全部の語が揃っていれば、何も引かず、runs.jsonl にも書かない。
func Run(ctx context.Context, opt Options) (RunRecord, error) {
	if _, err := time.Parse("2006-01-02", opt.Date); err != nil {
		return RunRecord{}, fmt.Errorf("date %q: %w", opt.Date, err)
	}
	if err := ValidateTerms(opt.Terms); err != nil {
		return RunRecord{}, err
	}
	if opt.Concurrency < 1 {
		return RunRecord{}, fmt.Errorf("concurrency must be at least 1")
	}
	logger := log.New(opt.Log, "", 0)
	started := opt.Now()

	skip := make([]bool, len(opt.Terms))
	obs := make([][]Observation, len(opt.Terms))
	var jobs []job
	for ti, t := range opt.Terms {
		if !opt.Force && dayIsComplete(opt.DataDir, t, opt.Date) {
			skip[ti] = true
			logger.Printf("skip  %-24s %s is already complete", t.Slug, opt.Date)
			continue
		}
		obs[ti] = make([]Observation, len(t.Countries))
		for ci := range t.Countries {
			jobs = append(jobs, job{ti, ci})
		}
	}
	if len(jobs) == 0 {
		logger.Printf("nothing to fetch: all %d terms already have %s (use -force to fetch again)", len(opt.Terms), opt.Date)
		return RunRecord{Date: opt.Date, Skipped: len(opt.Terms), Errors: []RunError{}}, nil
	}

	queue := make(chan job)
	var wg sync.WaitGroup
	for w := 0; w < opt.Concurrency; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range queue {
				t := opt.Terms[j.term]
				country := t.Countries[j.country]
				o := observe(ctx, opt.Client, t, country)
				obs[j.term][j.country] = o
				logObservation(logger, t, o)
			}
		}()
	}
	for _, j := range jobs {
		queue <- j
	}
	close(queue)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return RunRecord{}, fmt.Errorf("interrupted before all terms were fetched: %w", err)
	}

	rec := RunRecord{Date: opt.Date, Errors: []RunError{}}
	for ti, t := range opt.Terms {
		if skip[ti] {
			rec.Skipped++
			continue
		}
		results := obs[ti]
		sort.Slice(results, func(a, b int) bool { return results[a].Country < results[b].Country })
		for _, o := range results {
			rec.Observations++
			if o.Status == StatusError {
				rec.Errors = append(rec.Errors, RunError{Slug: t.Slug, Country: o.Country, Entity: o.Entity, Reason: o.Reason})
			}
		}
		if err := upsertDay(opt.DataDir, t.Slug, DayEntry{Date: opt.Date, Term: t.Term, Results: results}); err != nil {
			// 1 語のファイルが書けなくても、ほかの語は書く。失敗は run の Errors に残す。
			logger.Printf("ERROR %-24s store: %v", t.Slug, err)
			rec.Errors = append(rec.Errors, RunError{Slug: t.Slug, Reason: "store: " + err.Error()})
		}
	}

	rec.Attempts, rec.HTTP = opt.Client.Stats()
	rec.StartedAt = started.UTC().Format(time.RFC3339)
	rec.ElapsedSec = math.Round(opt.Now().Sub(started).Seconds()*10) / 10
	if err := appendRun(opt.RunsPath, rec); err != nil {
		return RunRecord{}, err
	}
	logger.Printf("done: observations=%d skipped=%d errors=%d attempts=%d http=%v elapsed=%.1fs",
		rec.Observations, rec.Skipped, len(rec.Errors), rec.Attempts, rec.HTTP, rec.ElapsedSec)
	return rec, nil
}

func observe(ctx context.Context, c *Client, t Term, country string) Observation {
	o := Observation{Country: country, Entity: t.Entity}
	res, err := c.Search(ctx, t.Term, country, t.Entity)
	if err != nil {
		var fe *FetchError
		if errors.As(err, &fe) {
			o.Status, o.Reason = StatusError, fe.Reason
		} else {
			o.Status, o.Reason = StatusError, err.Error()
		}
		return o
	}
	// 本番と同じ経路で、見つかると分かっている app が一覧に出ることを確かめる。
	if t.Expect != nil && !slices.Contains(res.TrackIDs, t.Expect.TrackID) {
		o.Status = StatusError
		o.Reason = fmt.Sprintf("self-check: trackId %d not in results", t.Expect.TrackID)
		return o
	}
	o.Status, o.ResultCount, o.TrackIDs = StatusOK, res.ResultCount, res.TrackIDs
	return o
}

func logObservation(l *log.Logger, t Term, o Observation) {
	if o.Status == StatusOK {
		l.Printf("ok    %s %-12s %-24s results=%d", o.Country, o.Entity, t.Slug, o.ResultCount)
		return
	}
	l.Printf("ERROR %s %-12s %-24s %s", o.Country, o.Entity, t.Slug, o.Reason)
}
