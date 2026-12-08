package store

// schemaVersion は現在のスキーマ版。PRAGMA user_version に記録する。
//
//	1: 棋譜を溜め込む前提の構成に変更
//	   - 時刻を UTC epoch 秒の INTEGER に（TEXT の辞書順比較はオフセットが
//	     混ざると壊れるため。索引も小さくなる）
//	   - KIF 本文を game_kifu に分離（一覧・検索が本文のページを歩かないように）
//	   - FTS5(trigram) で棋戦名・対局者・場所の部分一致検索
//	2: 取得元 URL（source_url）を追加。URL からの取り込みで出所を残すため
//	3: 棋譜本文を「登録された形式の原本」として持つ。
//	   game_kifu に format（kif/ki2/csa/…）と encoding（元の文字コード）を追加。
//	   変換は保存せず、要求時に行う（kicho/format）
//	4: 追跡中の中継（watches）を追加。2日制の対局で翌日また URL を貼り直さずに
//	   済むよう、「どのサイトのどの棋譜か」を再起動を跨いで持つ
//	5: 人が書く欄を games に追加。直した対局名（event_edited）と備考（note）。
//	   取得した値（event）は書き換えず別の列に持つ（Save の upsert が event を
//	   上書きするため。詳しくは gamesSchemaSQL）。検索の索引にも含める
//	6: エラーの印と派生棋譜（親子）を games に追加。
//	   - error_move / error: 本文を盤に当てられない最初の手と理由（0 = エラー無し）
//	   - body_digest: 本文の sha256。子が「作った時点の親」から変わったかを見るため
//	   - parent_id / relation / parent_digest: 派生棋譜（訂正など）の親との繋がり。
//	     **Save は触らない**（取り直しで親を保存し直しても子との繋がりが消えない）
//	7: 指摘（game_flags）を追加。人や利用側（ikkyoku）が「この手が違う」と外から付ける印。
//	   本文から計算し直すエラーの印（error_move）とは別に持ち、**Save は触らない**
//	8: 人が書く欄を広げる。直した先手・後手・場所・開始日時（black_edited / white_edited /
//	   place_edited / started_at_edited）。v5 の event_edited と同じく取得した値は書き換えず、
//	   **Save は触らない**。一覧の並びと日付の範囲検索は直した日時が勝つ（shownAtExpr の式の索引）。
//	   直した 3 つの文字列は検索の索引にも含める
const schemaVersion = 8

// schemaSQL は最新スキーマ。マイグレーションでも同じものを使う。
const schemaSQL = gamesSchemaSQL + gamesFTSSchemaSQL + watchesSchemaSQL + gameFlagsSchemaSQL

// gamesSchemaSQL は保存済みの棋譜（蔵書）。
const gamesSchemaSQL = `
CREATE TABLE IF NOT EXISTS games (
    id          TEXT PRIMARY KEY,
    source      TEXT NOT NULL,
    source_id   TEXT NOT NULL,
    source_url  TEXT NOT NULL DEFAULT '',
    event       TEXT NOT NULL DEFAULT '',
    handicap    TEXT NOT NULL DEFAULT '',
    place       TEXT NOT NULL DEFAULT '',
    black       TEXT NOT NULL DEFAULT '',
    white       TEXT NOT NULL DEFAULT '',
    started_at  INTEGER NOT NULL DEFAULT 0,
    end_mark    TEXT NOT NULL DEFAULT '',
    moves       INTEGER NOT NULL DEFAULT 0,
    created_at  INTEGER NOT NULL DEFAULT 0,
    updated_at  INTEGER NOT NULL DEFAULT 0,
    -- ここから下は人が書く欄。Save は触らない(upsert の SET にも INSERT の列にも入れない)。
    -- event_edited は直した対局名(空 = 直していない)。event に直接書かないのは、
    -- 取り直して保存した時点で upsert が event を上書きして編集が黙って消えるのと、
    -- 「直してあること」が判らなくなるため。
    event_edited TEXT NOT NULL DEFAULT '',
    note         TEXT NOT NULL DEFAULT '',
    -- v8: 直した先手・後手・場所・開始日時(空・0 = 直していない)。event_edited と同じ理由で
    -- 取得した値の列とは分けて持ち、Save は触らない。started_at_edited は started_at と同じ
    -- UTC epoch 秒(0 は「直していない」なので、取得した日時を「無し」に直すことはできない)。
    black_edited      TEXT NOT NULL DEFAULT '',
    white_edited      TEXT NOT NULL DEFAULT '',
    place_edited      TEXT NOT NULL DEFAULT '',
    started_at_edited INTEGER NOT NULL DEFAULT 0,
    -- エラーの印(v6)。本文から呼び出し側が計算して Save が書く(画面の値は使わない)。
    -- error_move は盤に当てられない最初の手(1 始まり。0 = エラー無し)、error はその理由。
    error_move  INTEGER NOT NULL DEFAULT 0,
    error       TEXT NOT NULL DEFAULT '',
    -- body_digest は本文(game_kifu.body)の sha256 の 16 進。Save と SaveDerived が書く。
    body_digest TEXT NOT NULL DEFAULT '',
    -- 派生棋譜(訂正など)の親との繋がり(v6)。書くのは SaveDerived だけで、Save は触らない
    -- (upsert の SET にも INSERT の列にも入れない)。親を消しても子は消さず、ここも空にしない
    -- (親が無いことは join で分かる)。parent_digest は子を作った時点の親の body_digest。
    parent_id     TEXT NOT NULL DEFAULT '',
    relation      TEXT NOT NULL DEFAULT '',
    parent_digest TEXT NOT NULL DEFAULT ''
);

-- 同じ棋譜を取り直しても重複させない。
CREATE UNIQUE INDEX IF NOT EXISTS idx_games_source ON games(source, source_id);
-- 一覧の既定の並び順(v8 から直した日時が勝つ式。shownAtIndexSQL)。
` + shownAtIndexSQL + `
-- 対局者の完全一致（部分一致は FTS 側）。
CREATE INDEX IF NOT EXISTS idx_games_black ON games(black);
CREATE INDEX IF NOT EXISTS idx_games_white ON games(white);
-- 親から子を引く(Children と一覧の子の件数)。
CREATE INDEX IF NOT EXISTS idx_games_parent ON games(parent_id);

-- 棋譜本文は分離する。1局を開くときだけ触るので、一覧・検索の
-- スキャンが本文のページを読まずに済む。
--
-- body は**登録された形式の原本**。整形し直さずそのまま持つ
-- (整形すると変化・コメント・不成などの情報が落ちるため)。
-- 文字コードは保存時に UTF-8 へ寄せ、encoding には元が何だったかを残す(主にデバッグ用)。
CREATE TABLE IF NOT EXISTS game_kifu (
    game_id  TEXT PRIMARY KEY REFERENCES games(id) ON DELETE CASCADE,
    format   TEXT NOT NULL DEFAULT 'kif',
    encoding TEXT NOT NULL DEFAULT 'utf-8',
    body     TEXT NOT NULL
);
`

// shownAtColumn は**画面に出す開始日時**(直した日時があればそれ、無ければ取得した日時)の式。
//
// ⚠️ **一覧の並び・日付の範囲検索・式の索引で同じ式を使うこと**(shownAtExpr)。SQLite の式の索引は
// クエリの式が索引の式と同じ形のときだけ使われるので、書き方を変えると黙って全件走査になる
// (`search_test.go` の `TestShownAtUsesIndex`)。
const shownAtColumn = `CASE WHEN started_at_edited <> 0 THEN started_at_edited ELSE started_at END`

// shownAtExpr はクエリ側(games g)の同じ式。
const shownAtExpr = `(CASE WHEN g.started_at_edited <> 0 THEN g.started_at_edited ELSE g.started_at END)`

// shownAtIndexSQL は一覧の並び順の式の索引(v8。それまでは started_at の素の索引)。
const shownAtIndexSQL = `CREATE INDEX IF NOT EXISTS idx_games_shown_at ON games((` + shownAtColumn + `) DESC);`

// gamesFTSSchemaSQL は games の部分一致検索の索引と、同期トリガ 3 つ。
//
// v4 → v5 の移行で作り直すので gamesSchemaSQL から分けてある(rebuildGamesFTSSQL)。
const gamesFTSSchemaSQL = `
-- 部分一致検索。日本語では既定の unicode61 トークナイザが使いものにならない
-- （CJK の連続を1トークンにするため前方一致しか効かない）ので trigram を使う。
-- content= の外部コンテンツ方式にして本文を二重に持たない。
-- 外部コンテンツ方式は列名で games を読むので、列名は games と一致させること。
-- 対局名・対局者・場所は取得した値と直した値(*_edited)の両方を引く。
-- ⚠️ 列を変えたら store.go の whereClause の LIKE 側も揃える。
CREATE VIRTUAL TABLE IF NOT EXISTS games_fts USING fts5(
    event, event_edited, black, white, place, note, black_edited, white_edited, place_edited,
    content='games', content_rowid='rowid', tokenize='trigram'
);

CREATE TRIGGER IF NOT EXISTS games_fts_ai AFTER INSERT ON games BEGIN
    INSERT INTO games_fts(rowid, event, event_edited, black, white, place, note, black_edited, white_edited, place_edited)
    VALUES (new.rowid, new.event, new.event_edited, new.black, new.white, new.place, new.note, new.black_edited, new.white_edited, new.place_edited);
END;

CREATE TRIGGER IF NOT EXISTS games_fts_ad AFTER DELETE ON games BEGIN
    INSERT INTO games_fts(games_fts, rowid, event, event_edited, black, white, place, note, black_edited, white_edited, place_edited)
    VALUES ('delete', old.rowid, old.event, old.event_edited, old.black, old.white, old.place, old.note, old.black_edited, old.white_edited, old.place_edited);
END;

CREATE TRIGGER IF NOT EXISTS games_fts_au AFTER UPDATE ON games BEGIN
    INSERT INTO games_fts(games_fts, rowid, event, event_edited, black, white, place, note, black_edited, white_edited, place_edited)
    VALUES ('delete', old.rowid, old.event, old.event_edited, old.black, old.white, old.place, old.note, old.black_edited, old.white_edited, old.place_edited);
    INSERT INTO games_fts(rowid, event, event_edited, black, white, place, note, black_edited, white_edited, place_edited)
    VALUES (new.rowid, new.event, new.event_edited, new.black, new.white, new.place, new.note, new.black_edited, new.white_edited, new.place_edited);
END;
`

// watchesSchemaSQL は追跡中の中継（UI の「仮の一覧」）。
//
// **棋譜本文は持たない。** ここが持つのは「どのサイトのどの棋譜か」
// （source / source_id / source_url）と、一覧で見分けるための最小限のメタだけ。
// 本文を保存するのは「棋譜保存」（games）の役目で、こちらは
// **2日制の対局で翌日また URL を貼り直さずに済むようにする**ためのもの。
//
// 主キーを (source, source_id) にしてあるのは games の UNIQUE 索引と同じ粒度。
// 同じ中継を何度取り直しても増えず、内容だけが最新化される
// （フロントの cardKey も同じ組み合わせでカードを同一視している）。
const watchesSchemaSQL = `
CREATE TABLE IF NOT EXISTS watches (
    source     TEXT NOT NULL,
    source_id  TEXT NOT NULL,
    source_url TEXT NOT NULL DEFAULT '',
    event      TEXT NOT NULL DEFAULT '',
    black      TEXT NOT NULL DEFAULT '',
    white      TEXT NOT NULL DEFAULT '',
    started_at INTEGER NOT NULL DEFAULT 0,
    end_mark   TEXT NOT NULL DEFAULT '',
    moves      INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL DEFAULT 0,
    updated_at INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (source, source_id)
);
`

// migrateV3ToV4SQL は v3（watches 無し）へ追跡中の中継を足す。
const migrateV3ToV4SQL = watchesSchemaSQL

// migrateV0SQL は「KIF 同居・時刻 TEXT」だった旧スキーマを v1 へ移す。
//
// 時刻は SQLite の strftime('%s', ...) で epoch に変換する。RFC3339 の
// オフセット付き文字列も正しく解釈され、Go の time.Parse と一致することを確認済み。
// 未設定（空文字）は NULL になるので COALESCE で 0 に落とす。
const migrateV0SQL = `
DROP INDEX IF EXISTS idx_games_source;
DROP INDEX IF EXISTS idx_games_started_at;
ALTER TABLE games RENAME TO games_old;
` + schemaSQL + `
INSERT INTO games (id, source, source_id, source_url, event, handicap, place,
                   black, white, started_at, end_mark, moves,
                   created_at, updated_at)
SELECT id, source, source_id, '', event, handicap, place,
       black, white,
       COALESCE(CAST(strftime('%s', started_at) AS INTEGER), 0),
       end_mark, moves,
       COALESCE(CAST(strftime('%s', created_at) AS INTEGER), 0),
       COALESCE(CAST(strftime('%s', updated_at) AS INTEGER), 0)
FROM games_old;

INSERT INTO game_kifu (game_id, format, encoding, body)
SELECT id, 'kif', 'utf-8', kif FROM games_old;

DROP TABLE games_old;
`

// legacyColumns は v0 の中でも古い（end_mark / moves を持たない）DB を
// 移行前に揃えるためのもの。列が既にある場合は呼び出し側でスキップする。
var legacyColumns = []struct{ name, ddl string }{
	{"end_mark", `ALTER TABLE games ADD COLUMN end_mark TEXT NOT NULL DEFAULT ''`},
	{"moves", `ALTER TABLE games ADD COLUMN moves INTEGER NOT NULL DEFAULT 0`},
}

// migrateV1ToV2SQL は v1（source_url 無し）へ列を足す。
const migrateV1ToV2SQL = `
ALTER TABLE games ADD COLUMN source_url TEXT NOT NULL DEFAULT '';
`

// migrateV2ToV3SQL は棋譜本文に形式と文字コードを持たせる。
// 既存データは KIF / UTF-8 として扱う（v3 より前は KIF しか登録できなかった）。
const migrateV2ToV3SQL = `
ALTER TABLE game_kifu RENAME COLUMN kif TO body;
ALTER TABLE game_kifu ADD COLUMN format TEXT NOT NULL DEFAULT 'kif';
ALTER TABLE game_kifu ADD COLUMN encoding TEXT NOT NULL DEFAULT 'utf-8';
`

// v4 → v5: 人が書く欄（直した対局名・備考）を games に足し、検索の索引に含める。
//
// 列が無ければ足し(v5Columns)、FTS とトリガは捨てて作り直してから
// 索引を games から組み直す。FTS5 は列を足せないので作り直すしかない。
// 呼び出し側(migrateV4ToV5)が 1 トランザクションで流す。
var v5Columns = []struct{ name, ddl string }{
	{"event_edited", `ALTER TABLE games ADD COLUMN event_edited TEXT NOT NULL DEFAULT ''`},
	{"note", `ALTER TABLE games ADD COLUMN note TEXT NOT NULL DEFAULT ''`},
}

// dropGamesFTSSQL は古い FTS とトリガを捨てる(作り直す前。v4 までは列が 4 つ、v7 までは直した対局者・場所を持たない)。
const dropGamesFTSSQL = `
DROP TRIGGER IF EXISTS games_fts_ai;
DROP TRIGGER IF EXISTS games_fts_ad;
DROP TRIGGER IF EXISTS games_fts_au;
DROP TABLE IF EXISTS games_fts;
`

// v5 → v6: エラーの印と派生棋譜（親子）の列。呼び出し側(migrateV5ToV6)が
// 足りない列だけを足し、索引を作り、既存の本文から body_digest を埋める。
var v6Columns = []struct{ name, ddl string }{
	{"error_move", `ALTER TABLE games ADD COLUMN error_move INTEGER NOT NULL DEFAULT 0`},
	{"error", `ALTER TABLE games ADD COLUMN error TEXT NOT NULL DEFAULT ''`},
	{"body_digest", `ALTER TABLE games ADD COLUMN body_digest TEXT NOT NULL DEFAULT ''`},
	{"parent_id", `ALTER TABLE games ADD COLUMN parent_id TEXT NOT NULL DEFAULT ''`},
	{"relation", `ALTER TABLE games ADD COLUMN relation TEXT NOT NULL DEFAULT ''`},
	{"parent_digest", `ALTER TABLE games ADD COLUMN parent_digest TEXT NOT NULL DEFAULT ''`},
}

const v6IndexSQL = `CREATE INDEX IF NOT EXISTS idx_games_parent ON games(parent_id);`

// v7 → v8: 人が書く欄を広げる(直した先手・後手・場所・開始日時)。v5 の列と一緒に
// migrateEditedColumns が足し、FTS を作り直す。並びの索引は式の索引に替える。
var v8Columns = []struct{ name, ddl string }{
	{"black_edited", `ALTER TABLE games ADD COLUMN black_edited TEXT NOT NULL DEFAULT ''`},
	{"white_edited", `ALTER TABLE games ADD COLUMN white_edited TEXT NOT NULL DEFAULT ''`},
	{"place_edited", `ALTER TABLE games ADD COLUMN place_edited TEXT NOT NULL DEFAULT ''`},
	{"started_at_edited", `ALTER TABLE games ADD COLUMN started_at_edited INTEGER NOT NULL DEFAULT 0`},
}

// v8IndexSQL は並びの索引を式の索引に替える(素の started_at の索引はもう使われない)。
const v8IndexSQL = `DROP INDEX IF EXISTS idx_games_started_at;
` + shownAtIndexSQL

// gameFlagsSchemaSQL は指摘（v7）。人や利用側が棋譜に外から付ける「この手が違う」の印。
//
// **本文から計算し直すエラーの印（games.error_move）とは別物。** あちらは「盤に当てられない」を
// kicho が保存のたびに見つけ直す値で、こちらは「盤には当たるが実際と違う」（記録の打ち間違いが
// 指せる手になっている・反則手）のように kicho には分からないことを外から書く欄。
//
//   - ⚠️ **Save（取り直し）は触らない。** 触ると取り直した時点で指摘が黙って消える
//   - 棋譜を消したら指摘も消える（ON DELETE CASCADE）。指摘は「その棋譜の本文」についてのもので、
//     派生棋譜（子）と違って人の成果物ではないため
//   - body_digest は付けた時点の games.body_digest。今の本文と違えば「指摘のあとに本文が
//     変わった」（Flag.Stale）。消すかどうかは付けた側が決める
//   - move は指摘する手（1 始まり）。0 は棋譜全体についての指摘
//   - 列名を by にしないこと（SQL の予約語）。誰が付けたかは flagged_by
const gameFlagsSchemaSQL = `
CREATE TABLE IF NOT EXISTS game_flags (
    id          TEXT PRIMARY KEY,
    game_id     TEXT NOT NULL REFERENCES games(id) ON DELETE CASCADE,
    move        INTEGER NOT NULL DEFAULT 0,
    reason      TEXT NOT NULL,
    flagged_by  TEXT NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL DEFAULT 0,
    body_digest TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_game_flags_game ON game_flags(game_id);
`

// rebuildGamesFTSSQL は FTS を作り直し、既存の games から索引を組み直す。
const rebuildGamesFTSSQL = gamesFTSSchemaSQL + `
INSERT INTO games_fts(games_fts) VALUES('rebuild');
`
