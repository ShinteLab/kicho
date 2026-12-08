package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 人が書く欄を広げた v8 のテスト（直した先手・後手・場所・開始日時）。
//
// ⚠️ 歯止めは —— **取り直して保存しても直した値が消えないこと**（Save が直した列に触ると、
// 中継を取り直した時点で人の編集が黙って消える）・**一覧の並びと日付の範囲検索が直した日時で
// 効くこと**（日付の無い棋譜に日付を入れても一覧の末尾に沈んだままになる）・**その式が索引に
// 当たること**（書き方を変えると黙って全件走査）・**直した対局者と場所で検索できること**
// （FTS と LIKE の両方）。

func TestEditsSurviveResave(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	rec, err := s.Save(ctx, sampleGame())
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2024, 10, 20, 9, 30, 0, 0, time.UTC)
	if err := s.Annotate(ctx, rec.ID, Edits{Event: "直した棋戦", Black: "直した先手", White: "直した後手",
		Place: "直した場所", StartedAt: at, Note: "備考"}); err != nil {
		t.Fatal(err)
	}

	// 取り直して保存（取得した値が変わる）。
	g := sampleGame()
	g.Black, g.White, g.Place = "取り直した先手", "取り直した後手", "取り直した場所"
	g.StartedAt = time.Date(2024, 10, 19, 10, 0, 0, 0, time.UTC)
	if _, err := s.Save(ctx, g); err != nil {
		t.Fatal(err)
	}

	got, err := s.Get(ctx, rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Black != "取り直した先手" || got.White != "取り直した後手" || got.Place != "取り直した場所" ||
		!got.StartedAt.Equal(g.StartedAt) {
		t.Errorf("取得した値 = %q %q %q %v（取り直した値になっていない）", got.Black, got.White, got.Place, got.StartedAt)
	}
	if got.BlackEdited != "直した先手" || got.WhiteEdited != "直した後手" || got.PlaceEdited != "直した場所" ||
		!got.StartedAtEdited.Equal(at) || got.EventEdited != "直した棋戦" || got.Note != "備考" {
		t.Errorf("直した値が消えた: %+v", got)
	}
	if got.DisplayBlack() != "直した先手" || got.DisplayWhite() != "直した後手" || got.DisplayPlace() != "直した場所" ||
		!got.DisplayStartedAt().Equal(at) || !got.IsEdited() {
		t.Errorf("表示の値が直した値になっていない: %q %q %q %v", got.DisplayBlack(), got.DisplayWhite(),
			got.DisplayPlace(), got.DisplayStartedAt())
	}

	// 空にすれば取り消し。表示は取得した値に戻る。
	if err := s.Annotate(ctx, rec.ID, Edits{}); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(ctx, rec.ID)
	if got.IsEdited() || got.DisplayBlack() != "取り直した先手" || !got.DisplayStartedAt().Equal(g.StartedAt) {
		t.Errorf("取り消せていない: %+v", got)
	}
}

func TestEditedStartedAtOrdersAndRanges(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	save := func(id string, at time.Time) Record {
		g := sampleGame()
		g.SourceID, g.StartedAt = id, at
		rec, err := s.Save(ctx, g)
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	old := save("old", time.Date(2024, 1, 1, 9, 0, 0, 0, time.UTC))
	mid := save("mid", time.Date(2024, 6, 1, 9, 0, 0, 0, time.UTC))
	none := save("none", time.Time{}) // 日付の無い棋譜（一覧の末尾に沈む）

	// 日付を入れると、その位置に並ぶ。
	if err := s.Annotate(ctx, none.ID, Edits{StartedAt: time.Date(2024, 3, 1, 9, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}
	// 取得した日付を直すと、直した日付で並ぶ（取得した値は 6 月のまま）。
	if err := s.Annotate(ctx, mid.ID, Edits{StartedAt: time.Date(2023, 12, 1, 9, 0, 0, 0, time.UTC)}); err != nil {
		t.Fatal(err)
	}

	list, err := s.Search(ctx, Query{})
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, r := range list {
		order = append(order, r.SourceID)
	}
	if strings.Join(order, ",") != "none,old,mid" {
		t.Errorf("並び = %v, want [none old mid]（直した日時の新しい順）", order)
	}

	// 範囲検索も直した日時で効く。
	got, err := s.Search(ctx, Query{From: time.Date(2024, 2, 1, 0, 0, 0, 0, time.UTC),
		To: time.Date(2024, 12, 31, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != none.ID {
		t.Errorf("範囲検索 = %d 件 %v, want 日付を入れた棋譜だけ（6 月を 12 月に直した棋譜は外れる）", len(got), got)
	}
	if n, _ := s.CountQuery(ctx, Query{From: time.Date(2023, 11, 1, 0, 0, 0, 0, time.UTC),
		To: time.Date(2023, 12, 31, 0, 0, 0, 0, time.UTC)}); n != 1 {
		t.Errorf("直した日付での件数 = %d, want 1", n)
	}
	_ = old
}

func TestEditedNamesAreSearchable(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	rec, err := s.Save(ctx, sampleGame())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Annotate(ctx, rec.ID, Edits{Black: "羽生善治九段", White: "谷川浩司", Place: "東京将棋会館"}); err != nil {
		t.Fatal(err)
	}
	// 3 文字以上は FTS、未満は LIKE。どちらの経路でも直した値で当たること。
	for _, text := range []string{"羽生善治", "谷川浩", "将棋会館", "羽生", "谷"} {
		got, err := s.Search(ctx, Query{Text: text})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 {
			t.Errorf("検索 %q = %d 件, want 1", text, len(got))
		}
	}
	// 取得した値でも当たる（どちらも引く）。
	if got, _ := s.Search(ctx, Query{Text: "佐々木勇気"}); len(got) != 1 {
		t.Errorf("取得した先手で当たらない: %d 件", len(got))
	}
}

// 一覧の並びと日付の範囲検索の式が、式の索引に当たること。
func TestShownAtUsesIndex(t *testing.T) {
	s := newTestStore(t)
	for _, q := range []string{
		`SELECT g.id FROM games g` + orderNewestFirst,
		`SELECT g.id FROM games g WHERE ` + shownAtExpr + ` >= 0`,
	} {
		rows, err := s.db.Query(`EXPLAIN QUERY PLAN ` + q)
		if err != nil {
			t.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		if !strings.Contains(strings.Join(plan, "\n"), "idx_games_shown_at") {
			t.Errorf("式の索引に当たっていない: %s\n%v", q, plan)
		}
	}
}

// v7 の DB（直した対局者・場所・日時の列が無い）を開くと v8 になり、既存の棋譜と直した対局名は
// そのまま・FTS は新しい列も引ける・並びの索引は式の索引に替わる。
func TestMigrateV7ToV8(t *testing.T) {
	path := filepath.Join(t.TempDir(), "v7.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rec, err := s.Save(ctx, sampleGame())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Annotate(ctx, rec.ID, Edits{Event: "直した棋戦", Note: "備考"}); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// v7 の形にする: 列と式の索引を外し、FTS を v7 のものに戻す。
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(dropGamesFTSSQL + `
        DROP INDEX idx_games_shown_at;
        ALTER TABLE games DROP COLUMN black_edited;
        ALTER TABLE games DROP COLUMN white_edited;
        ALTER TABLE games DROP COLUMN place_edited;
        ALTER TABLE games DROP COLUMN started_at_edited;
        CREATE INDEX idx_games_started_at ON games(started_at DESC);
    ` + gamesFTSSchemaV5SQL + `
        INSERT INTO games_fts(games_fts) VALUES('rebuild');
        PRAGMA user_version = 7;`); err != nil {
		t.Fatal(err)
	}
	db.Close()

	for i := 0; i < 2; i++ { // 2 回開いても壊れない
		s, err = Open(path)
		if err != nil {
			t.Fatalf("Open on v7 schema: %v", err)
		}
		var version int
		s.db.QueryRow(`PRAGMA user_version`).Scan(&version)
		if version != schemaVersion {
			t.Errorf("user_version = %d, want %d", version, schemaVersion)
		}
		got, err := s.Get(ctx, rec.ID)
		if err != nil || got.Body != rec.Body || got.EventEdited != "直した棋戦" || got.Note != "備考" {
			s.Close()
			t.Fatalf("%d 回目: 既存の棋譜が変わった: %+v, err = %v", i+1, got, err)
		}
		var n int
		s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'idx_games_started_at'`).Scan(&n)
		if n != 0 {
			t.Error("素の started_at の索引が残っている")
		}
		if i == 0 {
			if err := s.Annotate(ctx, rec.ID, Edits{Event: "直した棋戦", Black: "直した先手名", Note: "備考"}); err != nil {
				t.Fatal(err)
			}
		}
		if found, _ := s.Search(ctx, Query{Text: "直した先手名"}); len(found) != 1 {
			t.Errorf("%d 回目: 移行後に直した先手で検索できない（%d 件）", i+1, len(found))
		}
		if found, _ := s.Search(ctx, Query{Text: "竜王戦"}); len(found) != 1 {
			t.Errorf("%d 回目: 移行後に取得した棋戦名で検索できない（%d 件）", i+1, len(found))
		}
		s.Close()
	}
}
