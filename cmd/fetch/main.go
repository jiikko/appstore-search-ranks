// fetch は terms.yml の語を iTunes Search API で引き、順位つきの trackId を data/ に書く。
// 使い方は README.md。取れなかった観測が 1 件でもあれば、書いたあとに終了コード 1 で終わる。
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"time"

	"github.com/jiikko/appstore-search-ranks/internal/ranks"
)

func main() {
	os.Exit(run())
}

func run() int {
	var (
		termsPath   = flag.String("terms", "terms.yml", "語の一覧")
		dataDir     = flag.String("data", "data", "観測を書くディレクトリ")
		runsPath    = flag.String("runs", "runs.jsonl", "run の記録を追記するファイル")
		date        = flag.String("date", "", "観測の日付 YYYY-MM-DD (指定しなければ今日の JST)")
		interval    = flag.Duration("interval", 3*time.Second, "request の開始の間に空ける最小の間隔")
		concurrency = flag.Int("concurrency", 1, "同時に引く数")
		baseURL     = flag.String("base-url", "https://itunes.apple.com/search", "Search API の URL (テスト用)")
		force       = flag.Bool("force", false, "その日の分が既に揃っている語も取り直す")
	)
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: fetch [flags]\n\nterms.yml の語を引き、data/<slug>/<YYYY>/<MM>.yml の末尾にその日の分を足し、runs.jsonl に 1 行足す。\nその日の分が既に揃っている語は引かない (-force で取り直す)。全部揃っていれば何もしない。\n取れなかった観測があれば、書いたあとに終了コード 1 で終わる (0: 全部取れた、2: 実行できなかった)。\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	if *date == "" {
		jst := time.FixedZone("JST", 9*60*60)
		*date = time.Now().In(jst).Format("2006-01-02")
	}
	terms, err := ranks.LoadTerms(*termsPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fetch:", err)
		return 2
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	client := ranks.NewClient(*baseURL, *interval, []time.Duration{10 * time.Second, 30 * time.Second, 90 * time.Second})
	rec, err := ranks.Run(ctx, ranks.Options{
		Terms:       terms,
		DataDir:     *dataDir,
		RunsPath:    *runsPath,
		Date:        *date,
		Client:      client,
		Concurrency: *concurrency,
		Log:         os.Stdout,
		Now:         time.Now,
		Force:       *force,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "fetch:", err)
		return 2
	}
	if len(rec.Errors) > 0 {
		fmt.Fprintf(os.Stderr, "fetch: %d observation(s) failed\n", len(rec.Errors))
		return 1
	}
	return 0
}
