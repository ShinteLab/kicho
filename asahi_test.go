package kicho

import (
	"context"
	"net/http"
	"testing"

	"github.com/ShinteLab/kicho/scrape"
	"github.com/ShinteLab/kicho/store"
)

// fetcherWithAsahi は朝日の取得だけ記録用の transport に差し替えた Fetcher を返す。
func fetcherWithAsahi() (*Fetcher, *recordingTransport) {
	rt := &recordingTransport{}
	f := NewFetcher()
	f.asahi = &scrape.Asahi{Client: &http.Client{Transport: rt}}
	return f, rt
}

const asahiID = "697ae0c59a8e5b0ee9e2bb95"

// 朝日の URL は**汎用の URL（.kif として読む）より先に**朝日へ回すこと。
// 中継ページは HTML で、汎用の口に落ちると「KIF ではない」で終わる。
func TestFetchRoutesAsahi(t *testing.T) {
	tests := map[string]string{
		// 中継ページはまずページを取りに行く（そこから対局の一覧を辿る）。
		"中継ページ": "https://digital.asahi.com/shougi/asahicup_live/",
		// .kif の URL は url ではなく asahi として、その .kif へ直接行く。
		"kif": "https://digital.asahi.com/shougi/assets/kifu/" + asahiID + ".kif",
	}
	for name, in := range tests {
		t.Run(name, func(t *testing.T) {
			f, rt := fetcherWithAsahi()
			if _, err := f.Fetch(context.Background(), in); err == nil {
				t.Fatal("404 なのに成功した")
			}
			if len(rt.urls) != 1 || rt.urls[0] != in {
				t.Errorf("取りに行った先 = %v, want [%s]", rt.urls, in)
			}
		})
	}
}

// Refresh は棋譜 ID で .kif へ直接取りに行く。
func TestRefreshAsahi(t *testing.T) {
	f, rt := fetcherWithAsahi()
	if _, err := f.Refresh(context.Background(), store.SourceAsahi, asahiID); err == nil {
		t.Fatal("404 なのに成功した")
	}
	want := "https://digital.asahi.com/shougi/assets/kifu/" + asahiID + ".kif"
	if len(rt.urls) != 1 || rt.urls[0] != want {
		t.Errorf("取りに行った先 = %v, want [%s]", rt.urls, want)
	}
}

// 諸元は .kif の URL。保存・追跡のどちらも取得元から決め直し、その URL から棋譜 ID に戻せる。
func TestAsahiSourceURL(t *testing.T) {
	lib := newTestLibrary(t)
	ctx := context.Background()
	want := "https://digital.asahi.com/shougi/assets/kifu/" + asahiID + ".kif"
	in := Fetched{Source: store.SourceAsahi, SourceID: asahiID, SourceURL: "https://example.com/でたらめ", KIF: importSample}

	rec, err := lib.Save(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Source != store.SourceAsahi || rec.SourceURL != want {
		t.Errorf("Save: source = %q, url = %q", rec.Source, rec.SourceURL)
	}

	w, err := lib.Watch(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if w.SourceURL != want {
		t.Errorf("Watch: url = %q", w.SourceURL)
	}

	if got := RefetchableURL(store.SourceAsahi, want); got != want {
		t.Errorf("RefetchableURL = %q", got)
	}
	id, err := scrape.NewAsahi().ResolveID(ctx, want)
	if err != nil || id != asahiID {
		t.Errorf("諸元から棋譜 ID に戻せない: %q, %v", id, err)
	}
}
