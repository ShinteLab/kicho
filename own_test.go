package kicho

import (
	"context"
	"errors"
	"testing"

	"github.com/ShinteLab/kicho/store"
)

// 自分で起こした棋譜（own。2026-12-08）。
//
// ⚠️ 歯止めは —— **同じ ID で保存し直すと同じ棋譜を更新すること**（途中で保存して続きを
// 起こしてから保存し直す使い方。増えると棋譜タブに同じ対局が何件も並ぶ）・
// **別の ID は別の棋譜になること**・**取り直せない・追跡できないこと**（復元しても
// 「更新」が必ず失敗するカードを作らない）・**ID が空なら断ること**。
const ownMidway = `手合割：平手
手数----指手---------消費時間--
   1 ７六歩(77)
`

func TestSaveOwnUpserts(t *testing.T) {
	lib := newTestLibrary(t)
	ctx := context.Background()

	first, err := lib.SaveOwn(ctx, "study-1", ownMidway)
	if err != nil {
		t.Fatalf("SaveOwn: %v", err)
	}
	if first.Source != store.SourceOwn || first.SourceID != "study-1" || first.SourceURL != "" {
		t.Fatalf("取得元 = %q/%q/%q", first.Source, first.SourceID, first.SourceURL)
	}
	if first.Moves != 1 || first.Finished() {
		t.Fatalf("途中の棋譜: 手数 %d・終局 %v", first.Moves, first.Finished())
	}

	second, err := lib.SaveOwn(ctx, "study-1", importSample)
	if err != nil {
		t.Fatalf("SaveOwn（保存し直し）: %v", err)
	}
	if second.ID != first.ID {
		t.Fatalf("保存し直したら別の棋譜になった: %s → %s", first.ID, second.ID)
	}
	if second.Moves <= first.Moves || !second.Finished() {
		t.Fatalf("保存し直した中身: 手数 %d・終局 %v", second.Moves, second.Finished())
	}

	other, err := lib.SaveOwn(ctx, "study-2", ownMidway)
	if err != nil {
		t.Fatalf("SaveOwn（別の ID）: %v", err)
	}
	if other.ID == first.ID {
		t.Fatal("別の ID なのに同じ棋譜になった")
	}
	if n, err := lib.Count(ctx); err != nil || n != 2 {
		t.Fatalf("件数 = %d, %v（2 件のはず）", n, err)
	}
}

func TestSaveOwnRejectsEmptyID(t *testing.T) {
	lib := newTestLibrary(t)
	if _, err := lib.SaveOwn(context.Background(), "  ", ownMidway); !errors.Is(err, ErrNoInput) {
		t.Fatalf("空の ID: err = %v（ErrNoInput のはず）", err)
	}
}

func TestOwnIsNotRefetchable(t *testing.T) {
	lib := newTestLibrary(t)
	ctx := context.Background()
	if got := RefetchableURL(store.SourceOwn, "https://example.com/"); got != "" {
		t.Fatalf("RefetchableURL = %q（空のはず）", got)
	}
	if _, err := lib.Watch(ctx, Fetched{Source: store.SourceOwn, SourceID: "study-1"}); !errors.Is(err, ErrUnsupportedSource) {
		t.Fatalf("Watch: err = %v（ErrUnsupportedSource のはず）", err)
	}
	if _, err := lib.Refresh(ctx, store.SourceOwn, "study-1"); !errors.Is(err, ErrUnsupportedSource) {
		t.Fatalf("Refresh: err = %v（ErrUnsupportedSource のはず）", err)
	}
}
