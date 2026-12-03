# appstore-search-ranks

App Store の検索語ごとの順位を、毎日、定点観測して記録する repo です。
Records, once a day, the order of apps that the iTunes Search API returns for chosen search terms.

特定の app のための repo ではありません。どの app を作るか決める前の先行調査にも使えるように、語と順位だけを貯めます。

## 保存するもの

語・国・`entity` ごとに、iTunes Search API が返した順の `trackId` (上位 50 件まで。実際は 50 件より少なく返ることが多い) と、取得の成否です。

**保存しないもの**: app 名・開発者名・アイコンやスクリーンショットの URL・説明文・評価。応答にあっても読み捨てます。`internal/ranks/client.go` の `parseSearch` は `trackId` だけを読みます。ファイルにこれらが入らないことは、`TestRunStoresOnlyTrackIDs` が確かめます。名前が要るときは、`trackId` を [`lookup`](https://itunes.apple.com/lookup?id=424389933) で引いてください。

## 配置

```
terms.yml                                   語の一覧
runs.jsonl                                  run ごとの記録 (1 run 1 行。件数・所要・HTTP ステータス・失敗の一覧)
data/<slug>/<YYYY>/<MM>.yml                 1 語 × 1 か月。毎日、末尾に 1 日分を足す
```

```yaml
- date: "2026-12-07"
  term: final cut pro
  results:
    - country: jp
      entity: macSoftware
      status: ok
      resultCount: 31
      trackIds: [424389933, 1631624924, 408981434]
    - country: us
      entity: macSoftware
      status: error
      reason: http 500
```

- `status` は `ok` か `error`。`error` には `reason` が付き、`trackIds` は無い。
- 日付は JST で、ファイルの中は日付の昇順。
- 書き足すときは、既存の行を書き換えず、末尾に足す。git の差分は、その日のブロックの追加だけになる。
- 同じ日付でもう一度走らせると、その日の分が揃っている語 (`terms.yml` の国が全部 `ok`) は引かない。`error` があるか国が足りない語だけを引き直し、最後の 1 日分を置き換える。全部の語が揃っていれば何も引かず、`runs.jsonl` にも書かない。`-force` を付けると、揃っている語も取り直す。
- 最後より古い日付は書かない。
- 既存のファイルが読めないときは、上書きせず、失敗として残す。`TestRepoDataIsReadable` が、`data/` の全ファイルを読めるかを CI で検査する。
- 検索結果が 0 件・応答の形が違う・HTTP エラーは `error` にする。順位の「圏外」とは別物で、圏外は `ok` の `trackIds` に自分の `trackId` が無いこと。

読み出す側は、公開 URL から直接読めます。

```
https://raw.githubusercontent.com/jiikko/appstore-search-ranks/master/data/<slug>/<YYYY>/<MM>.yml
```

## 語を足す

`terms.yml` に 1 件足します。`term` と `note` は引用符で囲みます (数値・真偽値・日付に見える語でも、文字列のまま読むため)。

| 項目 | 意味 |
|---|---|
| `term` | 検索語 |
| `slug` | ディレクトリ名。英数字とハイフンだけ。語ごとに明示し、**一度決めたら変えない** (変えると履歴が別のディレクトリに分かれる) |
| `countries` | 引く国 (小文字 2 字) |
| `entity` | `macSoftware` など。同じ語を別の `entity` でも引くなら、別の件として足し、`slug` も分ける |
| `note` | 任意のメモ (動作には使わず、観測にも保存しない) |
| `expect.trackId` | 自己確認。見つかると分かっている app の `trackId`。一覧に無ければ `error` にする (抽出が空を返して「全部圏外」になるのを防ぐ) |

`go test ./...` が、`slug` の形と重複・国と `entity` の形・未知のキー・自己確認の有無を検査します。

## 動かす

```sh
go run ./cmd/fetch            # terms.yml を引いて data/ と runs.jsonl に書く
go run ./cmd/fetch -help      # 間隔・並列度・日付などのオプション
go test -race ./...
```

- 終了コードは 3 種類。全部取れたら 0、取れなかった観測があれば 1 (取れた分は書く)、実行できなければ 2。
- 引く間隔は 3 秒。Apple の文書にある「1 分あたり約 20 回」の目安に収めるためで、並列度は 1 から始めた。429・403・5xx と通信の失敗は、間隔を延ばして最大 3 回まで再試行する。
- [`daily-fetch`](.github/workflows/daily-fetch.yml) が毎日 03:13 JST に走り、`data/` と `runs.jsonl` を commit する。取れなかった観測があるときと、commit・push に失敗したときは、tracking issue が open のまま残る。push が弾かれたら、取り込んでから 3 回まで push し直す。

## 読むときの注意

- 順位は iTunes Search API の並び。実機の App Store の検索結果と同じ並びかは、確かめられていない。
- Search API の応答は、国・時間・端末で変わりうる。日ごとの揺れがあるので、読むときは 7 日間の中央値などで慣らす。平均は使わない。順位で意味を持つのは大小だけで、返る件数も日で違うので、圏外を固定の順位に置けないため。
- Search API 専用の利用規約は見つけられていない。懸念があれば、issue で知らせてほしい。
- App Store は Apple Inc. の商標。この repo は Apple と関係がない。
