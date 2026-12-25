package kicho

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

// asahiSite は digital.asahi.com の代役（Transport で横取りする。IsAsahiURL がホストを見るため）。
// missing の棋譜 ID は 404 にする。
type asahiSite struct {
	info    string
	kif     []byte
	missing map[string]bool
	mu      sync.Mutex
	urls    []string
}

func (s *asahiSite) RoundTrip(r *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.urls = append(s.urls, r.URL.String())
	s.mu.Unlock()
	rec := httptest.NewRecorder()
	p := r.URL.Path
	switch {
	case p == "/shougi/asahicup_live/":
		rec.WriteString(`<script>axios.get('/shougi/assets/json/asahicup_19th_kifu_info_all.json')</script>`)
	case p == "/shougi/assets/json/asahicup_19th_kifu_info_all.json":
		rec.WriteString(s.info)
	case strings.HasPrefix(p, "/shougi/assets/kifu/"):
		id := strings.TrimSuffix(strings.TrimPrefix(p, "/shougi/assets/kifu/"), ".kif")
		if s.missing[id] {
			rec.WriteHeader(http.StatusNotFound)
			break
		}
		rec.Write(s.kif)
	default:
		rec.WriteHeader(http.StatusNotFound)
	}
	resp := rec.Result()
	resp.Request = r
	return resp, nil
}

// asahiDayInfo は 2 月 11 日（準決勝 2 局と決勝）だけの対局の一覧。final は決勝の欄。
func asahiDayInfo(final string) string {
	return `[{"event_group_id":"a19","event_group_disp":"1","event_list":[{"event_id":"a19_20260211","event_disp":"1","event_game_list":[
 {"game_id":"a19_20260211_1","game_name":["準決勝"],"game_disp_status":"1","game_player_a":["丙山","三郎","九段","●"],"game_player_b":["乙川","二郎","名人・竜王","○"],"game_kifu_status":"fixed","game_kifu":["697ae0c278f23b5282104e60"]},
 {"game_id":"a19_20260211_2","game_name":["準決勝"],"game_disp_status":"1","game_player_a":["甲野","一郎","二冠","○"],"game_player_b":["丁田","四郎","七段","●"],"game_kifu_status":"fixed","game_kifu":["697ae0c378f23b5282104e62"]},
 {"game_id":"a19_20260211_3","game_name":["決勝"],"game_disp_status":"selected","game_player_a":["甲野","一郎","二冠","○"],"game_player_b":["乙川","二郎","名人・竜王","●"],` + final + `}]}]}]`
}

const asahiFinalFixed = `"game_kifu_status":"fixed","game_kifu":["697ae0c59a8e5b0ee9e2bb95"]`

func fetcherWithAsahiSite(t *testing.T, site *asahiSite) *Fetcher {
	t.Helper()
	kif, err := os.ReadFile(filepath.Join("scrape", "testdata", "asahi_final.kif"))
	if err != nil {
		t.Fatal(err)
	}
	site.kif = kif
	f := NewFetcher()
	f.asahi = &scrape.Asahi{Client: &http.Client{Transport: site}}
	return f
}

const asahiPageURL = "https://digital.asahi.com/shougi/asahicup_live/"

// 中継ページの URL からは、ページに並ぶ局を全部（並ぶ順に）取る。
func TestFetchAllAsahiPage(t *testing.T) {
	site := &asahiSite{info: asahiDayInfo(asahiFinalFixed)}
	f := fetcherWithAsahiSite(t, site)
	all, err := f.FetchAll(context.Background(), asahiPageURL)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"697ae0c278f23b5282104e60", "697ae0c378f23b5282104e62", asahiID}
	if len(all.Games) != len(want) || len(all.Skipped) != 0 {
		t.Fatalf("games = %d, skipped = %q", len(all.Games), all.Skipped)
	}
	for i, id := range want {
		g := all.Games[i]
		if g.Source != store.SourceAsahi || g.SourceID != id ||
			g.SourceURL != "https://digital.asahi.com/shougi/assets/kifu/"+id+".kif" || g.Empty() {
			t.Errorf("games[%d] = %s %s %s", i, g.Source, g.SourceID, g.SourceURL)
		}
	}
}

// 取れない局（対局中・取得の失敗）は理由を残し、取れた局はそのまま返す。
func TestFetchAllAsahiSkips(t *testing.T) {
	site := &asahiSite{
		info:    asahiDayInfo(`"game_kifu_status":"live","game_kifu":["kc-xxxx"]`),
		missing: map[string]bool{"697ae0c378f23b5282104e62": true},
	}
	f := fetcherWithAsahiSite(t, site)
	all, err := f.FetchAll(context.Background(), asahiPageURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Games) != 1 || all.Games[0].SourceID != "697ae0c278f23b5282104e60" {
		t.Fatalf("games = %+v", all.Games)
	}
	if len(all.Skipped) != 2 ||
		!strings.HasPrefix(all.Skipped[0], "準決勝 甲野一郎二冠 − 丁田四郎七段: ") ||
		!strings.Contains(all.Skipped[1], "対局中") || !strings.Contains(all.Skipped[1], "決勝 甲野一郎二冠") {
		t.Errorf("skipped = %q", all.Skipped)
	}
}

// 1 局も取れなければエラー（理由は全部載せる）。
func TestFetchAllAsahiNothing(t *testing.T) {
	site := &asahiSite{
		info:    asahiDayInfo(`"game_kifu_status":"live","game_kifu":["kc-xxxx"]`),
		missing: map[string]bool{"697ae0c278f23b5282104e60": true, "697ae0c378f23b5282104e62": true},
	}
	f := fetcherWithAsahiSite(t, site)
	_, err := f.FetchAll(context.Background(), asahiPageURL)
	if err == nil || !strings.Contains(err.Error(), "取れる対局がありません") || !strings.Contains(err.Error(), "対局中") {
		t.Errorf("err = %v", err)
	}
}

// .kif の URL はその 1 局だけ（ページへは行かない）。
func TestFetchAllAsahiKifURL(t *testing.T) {
	site := &asahiSite{info: asahiDayInfo(asahiFinalFixed)}
	f := fetcherWithAsahiSite(t, site)
	in := "https://digital.asahi.com/shougi/assets/kifu/" + asahiID + ".kif"
	all, err := f.FetchAll(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Games) != 1 || all.Games[0].SourceID != asahiID || len(site.urls) != 1 || site.urls[0] != in {
		t.Errorf("games = %d, urls = %v", len(all.Games), site.urls)
	}
}

// 朝日以外は Fetch と同じ 1 局。
func TestFetchAllSingle(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(importSample))
	}))
	t.Cleanup(srv.Close)
	all, err := NewFetcher().FetchAll(context.Background(), srv.URL+"/a.kif")
	if err != nil {
		t.Fatal(err)
	}
	if len(all.Games) != 1 || all.Games[0].Source != store.SourceURL || len(all.Skipped) != 0 {
		t.Errorf("all = %+v", all)
	}
}
