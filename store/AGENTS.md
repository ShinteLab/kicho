# store/AGENTS.md

SQLite への永続化。全体像はルートの `AGENTS.md`。

⚠️ **使う側はこのパッケージを直接呼ばない。** `kicho.Library` を通す
（`Library.Store()` は公開していない）。ここに操作を足したら `Library` にも口を足す。

## ドライバ

**PureGo の `modernc.org/sqlite`**。cgo 不要でクロスコンパイルが通る。
`mattn/go-sqlite3` に置き換えないこと。

## 接続設定（`dsn`）

**PRAGMA は DSN に載せる。`Open` で1回 `Exec` する形にしないこと。**
PRAGMA は接続ごとの設定で、`database/sql` は接続が壊れれば黙って張り直すため、
1回きりの `Exec` だとそのとき既定へ戻る（`foreign_keys` が OFF に戻ると
`Delete` しても `game_kifu` に本文が残り、誰も気づかない）。

| PRAGMA | 理由 |
|---|---|
| `busy_timeout(5000)` | 既定 0 は待たずに `database is locked`。同じ DB を複数のプロセスが開きうるので待たせる |
| `journal_mode(WAL)` | 読みが書きをブロックしない。DB ファイルに永続する設定（`-wal` / `-shm` が並ぶ） |
| `foreign_keys(1)` | `game_kifu` の `ON DELETE CASCADE`（既定は OFF） |

⚠️ **パスに `file:` を付けないこと。** 付けると `SQLITE_OPEN_URI` で URI として
解釈され、Windows のパス（`D:\...`）やスペース・`#` を含むパスが壊れる。
付けなければドライバは最初の `?` より前をパスとしてそのまま渡す
（`open_test.go` の `TestOpenHandlesAwkwardPath` で固定）。

接続は `SetMaxOpenConns(1)` で1本に絞ってある。同一プロセス内の書き込みはこれで
直列化され、プロセスをまたぐ競合は上の WAL と busy_timeout が受け持つ。
そのため**止まらないクエリが1つあると以後が全部待たされる**。呼び出し側は
期限付きの ctx を渡すこと（`_cmd/kicho/kifuservice.go` の `dbContext`）。

## スキーマ

棋譜を溜め込んでいく前提で組んである。定義は `schema.go`。

```
games       メタデータのみ（小さく保つ）
game_kifu   KIF 本文（game_id で 1:1、ON DELETE CASCADE）
games_fts   FTS5(trigram) の外部コンテンツ索引 + 同期トリガ3つ
watches     追跡中の中継（＝仮の一覧。棋譜本文は持たない）
game_flags  指摘（人や利用側が外から付ける印。game_id で N:1、ON DELETE CASCADE。v7）
```

`(source, source_id)` に UNIQUE 制約があり、**同じ棋譜を取り直しても重複せず、
kicho 自前の `id` と `created_at` は維持されたまま内容だけ更新される**
（`/kifu/{id}` の URL が変わらないことが重要）。

**設計上ゆずれない点:**

- **時刻は UTC epoch 秒の INTEGER。** TEXT の RFC3339 で持つと、
  オフセット表記が混ざった瞬間に辞書順比較が壊れる
  （`...T10:00:00+09:00` と同時刻の `...T01:00:00Z` が逆転する）。
  `ORDER BY started_at` と範囲検索が索引で効くのはこの形だから。
- **KIF 本文を `games` に戻さない。** 一覧・検索は本文を使わないのに、
  行に本文があるとページあたりの行数が激減してスキャンが遅くなる。
  `Get` / `List` だけが `game_kifu` を join する。
- **`moves` は列として持つ。** 一覧で本文を読まずに手数を出すため。
  KIF の書式を知っているのは呼び出し側なので `store` では数えず受け取る。

### 人が書く欄（`event_edited` / `note`。v5。`black_edited` / `white_edited` / `place_edited` / `started_at_edited`。v8）

直した対局名・先手・後手・場所・開始日時と備考。書くのは `Annotate` だけ（**全部の欄をまとめて書く**。
ゼロ値の欄は「直していない」に戻る）。⚠️ **手合割・手数・終局は直す欄を持たない**（本文の指し手から決まる）。

- ⚠️ **`Save` はこの列に触らない**（upsert の SET にも INSERT の列にも入れない）。
  入れると取り直して保存した時点で人の編集が黙って消える
  （`store_test.go` の `TestAnnotateSurvivesResave`・`edit_test.go` の `TestEditsSurviveResave`）
- ⚠️ **取得した値（`event` / `black` / `white` / `place` / `started_at`）を書き換えない。** 直した値は
  `*_edited` に置き、表示だけが `Record.DisplayEvent` / `DisplayBlack` などで差し替える。
  **`httpapi` は取得した値のまま配る**（`TestListEndpointServesFetchedValues`）
- **一覧の並びと日付の範囲検索は直した日時が勝つ**（`shownAtExpr`）。⚠️ **式は `shownAtExpr` のまま使うこと** ——
  式の索引 `idx_games_shown_at` はクエリの式が同じ形のときだけ使われ、書き換えると黙って全件走査になる
  （`TestShownAtUsesIndex`）。`started_at_edited` の 0 は「直していない」なので、取得した日時を
  「無し」には直せない
- 直した文字列（`event_edited` / `black_edited` / `white_edited` / `place_edited`）と `note` は `games_fts` に入れてある。
  ⚠️ **FTS の列を変えたら `whereClause` の LIKE 側も揃える**（語の長さで当たり外れが割れる）。
  ⚠️ **FTS の定義は最新の 1 つしか無い**ので、v5 と v8 の列は 1 つの移行（`migrateEditedColumns`）で足す。
  古い版の DB を組み立てるテストは最新の `gamesFTSSchemaSQL` ではなく `gamesFTSSchemaV5SQL` を使う

### エラーの印と本文のダイジェスト（`error_move` / `error` / `body_digest`。v6）

- `error_move` は本文を盤に当てられない最初の手（1 始まり。0 = エラー無し）、`error` はその理由。
  `moves` と同じく**書式を知っている呼び出し側が本文から計算して渡す**（`kicho.inspectBody`）。
  **エラーがあっても保存は断らない**（原本を残すのが役目。訂正は kicho の外）
- `body_digest` は本文の sha256（16 進）。`Save` / `SaveDerived` が本文から計算する。
  移行（v5 → v6）で既存の行も埋める

### 派生棋譜（親子。`parent_id` / `relation` / `parent_digest`。v6）

保存済みの棋譜（親）から作った棋譜（子。訂正など）。書くのは `SaveDerived` だけ。

- 子は**毎回新しい棋譜**（`source = derived`、`source_id` は新しい UUID）。取り直せない
- ⚠️ **`Save` は親子の 3 列に触らない**（upsert の SET にも INSERT の列にも入れない）。
  入れると親を取り直して保存した時点で子との繋がりが消える。⚠️ **`Save` は `derived` を断る**
  （親の無い子ができる）
- `parent_digest` は**子を作った時点の親の `body_digest`**。読むたびに親と比べて
  `Record.ParentChanged`（親が取り直されて本文が変わった）を出す
- ⚠️ **親を消しても子は消さず、`parent_id` も空にしない。** 訂正は人の手間がかかった成果なので
  親と一緒に消えては困る。親が無いことは join で分かる（`Record.ParentMissing`）
- 親の有無・親のダイジェスト・子の件数（`Record.Children`）は `metaColumns` で読む。
  ⚠️ **読み口の FROM には必ず `joinParent` を付ける**（`whereClause` と `Get` / `FindBySource` / `List`）

### 指摘（`game_flags`。v7）

人や利用側（ikkyoku）が「この手が実際と違う」と外から付ける印。書くのは `AddFlag` / `RemoveFlag` だけ。

- **エラーの印（`error_move`）とは別物。** あちらは kicho が保存のたびに本文から見つけ直す
  「盤に当てられない手」、こちらは kicho には分からないこと（指せるが実際と違う手・反則手）
- ⚠️ **`Save` は `game_flags` に触らない。** 触ると取り直した時点で指摘が黙って消える
- `body_digest` は**付けた時点の `games.body_digest`**。読むたびに今の本文と比べて
  `Flag.Stale` / `Record.FlagsStale`（指摘のあとに本文が変わった）を出す。外すかは付けた側が決める。
  付けるとき棋譜のダイジェストが空（v6 より前の保存のまま）なら本文から埋める
- 棋譜を消したら指摘も消える（`ON DELETE CASCADE`）。指摘はその本文についてのもので、
  派生棋譜（子）と違って人の成果物として残す理由が無い
- `move` は 1 始まり、**0 は棋譜全体についての指摘**。`Record.FlaggedMove` は 1 以上の手の
  うち最も若いもの（0 なら棋譜全体の指摘だけか指摘なし。有無は `Record.Flags` で見る）
- 件数・最も若い手・古くなったか（`Record.Flags` / `FlaggedMove` / `FlagsStale`）は `metaColumns` の
  副問い合わせで読む。「要確認」の絞り込み（`Query.NeedsAttention`）は `whereClause` に置く
- ⚠️ **列名を `by` にしないこと**（SQL の予約語）。誰が付けたかは `flagged_by`

### watches

- 主キーは `(source, source_id)`。`games` の UNIQUE 索引ともフロントの `cardKey` とも
  同じ粒度なので、同じ中継を何度取り直しても増えない
- 並びは `created_at DESC`（**追跡し始めた順**）。⚠️ `updated_at` にすると
  取り直すたびにカードの位置が入れ替わる
- 持つのは取得元とメタ（棋戦名・対局者・開始日時・手数・終局種別）だけ。
  **KIF 本文・手合割・場所・文字コードは持たない**（表示用の写しであって原本ではない）

## マイグレーション

`PRAGMA user_version` で版を管理する（`migrate.go`）。

- v5 → v6（`migrateV5ToV6`）は**どの版から来ても最後に通す**（足りない列だけ足し、
  `body_digest` が空の行だけ埋めるので何度流しても同じ）。⚠️ 接続は 1 本なので、
  **トランザクションを持ったまま `db.Query` しないこと**（止まる）

- 版を上げるときは `schemaVersion` を増やし、移行 SQL を足す
- v1 より前の DB は `user_version` が 0 なので、`games` の形
  （`kif` 列の有無）で「新規」「旧スキーマ」を判定している
- 移行は1トランザクション。失敗すれば元の `games` が残る
- **自分より新しい版の DB は開かない**（`ErrSchemaTooNew`）。
  このライブラリを使うアプリは別々にビルドされるので、片方だけ更新した状態で
  同じ DB を指すと版が食い違いうる。黙って開くと後段が `no such column` で落ちて
  原因が分からなくなるため、`Open` の時点で理由を返す。
  ⚠️ **`version >= schemaVersion` で早期 return する形にしないこと**
- ⚠️ **版を上げると、DB を共用している場合に更新していないアプリが開けなくなる**。
  どちらもビルドし直せば解消する

時刻の変換は SQLite の `strftime('%s', ...)` で行う。RFC3339 のオフセット付き
文字列も正しく解釈され、Go の `time.Parse` と一致することを確認済み。

## 検索

`Search(ctx, Query)` — 棋戦名（取得した値と直した値）・対局者・場所・備考の部分一致、開始日の範囲、
終局済みのみ、件数制限。KIF 本文は返さない。件数は `CountQuery(ctx, Query)`。

**条件の組み立ては `whereClause` に 1 か所だけ置く。** `Search` と `CountQuery` が
共有していて、片方にだけ条件を足すと UI の「N 件中 M 件」が嘘になる。

`Limit 0` は**無制限のまま**にしておく。上限はアプリの一覧（`kicho.Library.Search`）
だけが掛ける。`httpapi` の `GET /kifu` は外部ツールが全件を期待するので通さない。

**trigram は 3 文字以上でないと索引が効かない**（実測: `"竜王戦"` は一致、
`"決勝"` は不一致）。そのため 3 文字未満は `LIKE` へフォールバックする
（`MinTrigramLen`）。UI では 3 文字未満のとき「全件走査になる」旨を出している。

既定の unicode61 トークナイザは日本語では使えない（CJK の連続を 1 トークンに
するため前方一致しか効かない）。**`tokenize='trigram'` を外さないこと。**

FTS のクエリは `escapeFTS` でフレーズとしてくくる（`OR` や `NEAR()` を
検索語として入力されても構文エラーにしないため）。`LIKE` 側は `escapeLike` で
`%` `_` を無効化する。
