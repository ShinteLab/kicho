package scrape

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// asahiPage は中継ページ(digital.asahi.com/shougi/asahicup_live/)の、対局の一覧を読む JS の部分を写したもの。
const asahiPage = `<!DOCTYPE html><html><body><div id="MainInner">
<div class="Section ShougiMod kifuMod" id="kifuPlayerBox" v-cloak></div>
<script>
      Vue.onMounted(() => {
        axios
          .get('/shougi/assets/json/eventsearch/a19_honsen.json');
        axios
          .get('/shougi/assets/json/asahicup_19th_kifu_info_all.json')
          .then((response) => {});
      });
        kifuBoardUrl.value = url.startsWith('/shougi/') ? url : kifu_status == 'live' ? ` + "`https://kif.mken.io/shogi_conv?apikey=X&playid=${url}`" + ` : ` + "`/shougi/assets/kifu/${url}.kif`" + `;
</script></div></body></html>`

// asahiInfo は対局の一覧(asahicup_19th_kifu_info_all.json)と同じ形で作ったもの。対局者は架空。
//
//   - 表示しない開催日(event_disp "0")が最後にある → 飛ばして 2 月 11 日を選ぶ
//   - 2 月 11 日は準決勝 2 局と決勝。決勝が selected
const asahiInfo = `[{"event_group_id":"a19","event_group_name":"第99回 架空杯将棋オープン戦","event_group_disp":"1","event_list":[
 {"event_id":"a19_20260122","event_name":"1月22日（木）本戦1・2回戦","event_disp":"1","event_game_list":[
  {"game_id":"a19_20260122_2","game_disp_status":"disabled","game_live_status":"不戦","game_kifu_status":"fixed","game_kifu":[]},
  {"game_id":"a19_20260122_3","game_disp_status":"selected","game_live_status":"終局","game_kifu_status":"fixed","game_kifu":["695e0a05667d38f8932aa978"]}]},
 {"event_id":"a19_20260211","event_name":"2月11日（水・祝）準決勝・決勝","event_disp":"1","event_game_list":[
  {"game_id":"a19_20260211_1","game_name":["第99回","架空杯将棋オープン戦","準決勝"],"game_disp_status":"1","game_live_status":"終局","game_player_a":["丙山","三郎","九段","●"],"game_player_b":["乙川","二郎","名人・竜王","○"],"game_kifu_status":"fixed","game_kifu":["697ae0c278f23b5282104e60"]},
  {"game_id":"a19_20260211_2","game_name":["第99回","架空杯将棋オープン戦","準決勝"],"game_disp_status":"1","game_live_status":"終局","game_player_a":["甲野","一郎","二冠","○"],"game_player_b":["丁田","四郎","七段","●"],"game_kifu_status":"fixed","game_kifu":["697ae0c378f23b5282104e62"]},
  {"game_id":"a19_20260211_3","game_name":["第99回","架空杯将棋オープン戦","決勝"],"game_disp_status":"selected","game_live_status":"終局","game_player_a":["甲野","一郎","二冠","○"],"game_player_b":["乙川","二郎","名人・竜王","●"],"game_kifu_status":"fixed","game_kifu":["697ae0c59a8e5b0ee9e2bb95"]}]},
 {"event_id":"a19_20260301","event_name":"まだ出さない","event_disp":"0","event_game_list":[]}
]}]`

const asahiFinalID = "697ae0c59a8e5b0ee9e2bb95"

// testdata/asahi_final.kif は朝日の .kif と同じ形で作った架空の対局(指し手は乱数で選んだ合法手)。
// 棋譜 ID は URL の形の例で、中身とは関係ない。

// newAsahiServer は朝日の代役を立てて、そこを向いた Asahi を返す。
// info は対局の一覧(JSON)。kif の取得回数を数える。
func newAsahiServer(t *testing.T, info string) (*Asahi, *httptest.Server, *int) {
	t.Helper()
	kif, err := os.ReadFile(filepath.Join("testdata", "asahi_final.kif"))
	if err != nil {
		t.Fatal(err)
	}

	hits := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/shougi/asahicup_live/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=UTF-8")
		w.Write([]byte(asahiPage))
	})
	mux.HandleFunc("/shougi/assets/json/asahicup_19th_kifu_info_all.json", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(info))
	})
	mux.HandleFunc("/shougi/assets/kifu/"+asahiFinalID+".kif", func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Write(kif) // 朝日は Content-Type を付けずに UTF-8 で返す
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	return &Asahi{Client: &http.Client{Timeout: 5 * time.Second}, BaseURL: srv.URL}, srv, &hits
}

// 中継ページ・.kif・棋譜 ID のどれを渡しても同じ ID に解決されること。
// 中継ページはページを開いたときに表示される対局(最後の開催日の selected)になる。
func TestAsahiResolveID(t *testing.T) {
	a, srv, _ := newAsahiServer(t, asahiInfo)
	ctx := context.Background()

	inputs := map[string]string{
		"中継ページ": srv.URL + "/shougi/asahicup_live/",
		"kif":   srv.URL + "/shougi/assets/kifu/" + asahiFinalID + ".kif",
		"棋譜 ID": asahiFinalID,
		"前後の空白": "  " + asahiFinalID + "\n",
	}
	for name, in := range inputs {
		t.Run(name, func(t *testing.T) {
			got, err := a.ResolveID(ctx, in)
			if err != nil {
				t.Fatal(err)
			}
			if got != asahiFinalID {
				t.Errorf("ResolveID = %q, want %q", got, asahiFinalID)
			}
		})
	}
}

func TestAsahiResolveIDErrors(t *testing.T) {
	ctx := context.Background()

	t.Run("棋譜 ID の形でない", func(t *testing.T) {
		a, _, _ := newAsahiServer(t, asahiInfo)
		if _, err := a.ResolveID(ctx, "../etc/passwd"); err == nil {
			t.Error("通ってしまった")
		}
	})

	t.Run("対局の一覧を持たないページ", func(t *testing.T) {
		mux := http.NewServeMux()
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>記事</html>")) })
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		a := &Asahi{BaseURL: srv.URL}
		_, err := a.ResolveID(ctx, srv.URL+"/shougi/articles/x.html")
		if err == nil || !strings.Contains(err.Error(), "対局の一覧が見つかりません") {
			t.Errorf("err = %v", err)
		}
	})

	t.Run("対局中は取れない", func(t *testing.T) {
		live := strings.Replace(asahiInfo,
			`"game_kifu_status":"fixed","game_kifu":["697ae0c59a8e5b0ee9e2bb95"]`,
			`"game_kifu_status":"live","game_kifu":["kc-xxxx"]`, 1)
		a, srv, _ := newAsahiServer(t, live)
		_, err := a.ResolveID(ctx, srv.URL+"/shougi/asahicup_live/")
		if err == nil || !strings.Contains(err.Error(), "対局中") {
			t.Errorf("err = %v", err)
		}
	})
}

// 指し直しがあると棋譜 ID が複数並ぶ。ページと同じく最後(最新)を取る。
func TestAsahiResolveIDRematch(t *testing.T) {
	rematch := strings.Replace(asahiInfo, `"game_kifu":["697ae0c59a8e5b0ee9e2bb95"]`,
		`"game_kifu":["000000000000000000000001","697ae0c59a8e5b0ee9e2bb95"]`, 1)
	a, srv, _ := newAsahiServer(t, rematch)
	got, err := a.ResolveID(context.Background(), srv.URL+"/shougi/asahicup_live/")
	if err != nil {
		t.Fatal(err)
	}
	if got != asahiFinalID {
		t.Errorf("ResolveID = %q, want %q", got, asahiFinalID)
	}
}

// .kif を原本のまま取り、メタデータは解析して取る。
func TestAsahiFetchGame(t *testing.T) {
	a, _, hits := newAsahiServer(t, asahiInfo)
	g, err := a.FetchGame(context.Background(), asahiFinalID)
	if err != nil {
		t.Fatal(err)
	}
	if *hits != 1 {
		t.Errorf("hits = %d", *hits)
	}
	if g.SourceID != asahiFinalID || g.Encoding != "utf-8" {
		t.Errorf("SourceID = %q, Encoding = %q", g.SourceID, g.Encoding)
	}
	if g.Doc.Event != "第99回架空杯将棋オープン戦決勝" {
		t.Errorf("Event = %q", g.Doc.Event)
	}
	if !strings.Contains(g.Doc.Black, "甲野") || !strings.Contains(g.Doc.White, "乙川") {
		t.Errorf("Black = %q, White = %q", g.Doc.Black, g.Doc.White)
	}
	if g.Doc.EndMark() != "投了" {
		t.Errorf("EndMark = %q", g.Doc.EndMark())
	}
	// 原本のまま(整形し直さない)。
	if !strings.Contains(g.KIF, "# --- 棋譜解説 V2.95 棋譜ファイル ---") {
		t.Error("原本のヘッダが落ちている")
	}
}

func TestAsahiFetchKifuNotFound(t *testing.T) {
	a, _, _ := newAsahiServer(t, asahiInfo)
	if _, err := a.FetchKifu(context.Background(), "000000000000000000000000"); err == nil {
		t.Error("404 なのに成功した")
	}
}

func TestIsAsahiURL(t *testing.T) {
	tests := map[string]bool{
		"https://digital.asahi.com/shougi/asahicup_live/":                           true,
		"https://www.asahi.com/shougi/asahicup_live/":                               false, // 古い中継ページ(作りが違う)
		"https://digital.asahi.com/shougi/assets/kifu/697ae0c59a8e5b0ee9e2bb95.kif": true,
		"https://digital.asahi.com/articles/ASV00000.html":                          false, // 将棋以外
		"https://example.com/shougi/asahicup_live/":                                 false,
		"https://live.shogi.or.jp/oui/kifu/67/oui202607290101.kif":                  false,
		"697ae0c59a8e5b0ee9e2bb95":                                                  false,
	}
	for in, want := range tests {
		if got := IsAsahiURL(in); got != want {
			t.Errorf("IsAsahiURL(%q) = %v, want %v", in, got, want)
		}
	}
}

// 中継ページからは、表示される開催日の局を全部(ページに並ぶ順)。名前は一覧から作る。
func TestAsahiResolveGames(t *testing.T) {
	a, srv, _ := newAsahiServer(t, asahiInfo)
	refs, err := a.ResolveGames(context.Background(), srv.URL+"/shougi/asahicup_live/")
	if err != nil {
		t.Fatal(err)
	}
	want := []AsahiGameRef{
		{ID: "697ae0c278f23b5282104e60", Label: "準決勝 丙山三郎九段 − 乙川二郎名人・竜王"},
		{ID: "697ae0c378f23b5282104e62", Label: "準決勝 甲野一郎二冠 − 丁田四郎七段"},
		{ID: asahiFinalID, Label: "決勝 甲野一郎二冠 − 乙川二郎名人・竜王"},
	}
	if len(refs) != len(want) {
		t.Fatalf("refs = %+v", refs)
	}
	for i := range want {
		if refs[i].ID != want[i].ID || refs[i].Label != want[i].Label || refs[i].Err != nil {
			t.Errorf("refs[%d] = %+v, want %+v", i, refs[i], want[i])
		}
	}
}

// 対局中の局は理由付きで入る(取れないことを使う側が出せるように)。不戦の局は入らない。
func TestAsahiResolveGamesLiveAndDisabled(t *testing.T) {
	info := strings.Replace(asahiInfo,
		`"game_kifu_status":"fixed","game_kifu":["697ae0c59a8e5b0ee9e2bb95"]`,
		`"game_kifu_status":"live","game_kifu":["kc-xxxx"]`, 1)
	info = strings.Replace(info,
		`"game_disp_status":"1","game_live_status":"終局","game_player_a":["甲野"`,
		`"game_disp_status":"disabled","game_live_status":"不戦","game_player_a":["甲野"`, 1)
	a, srv, _ := newAsahiServer(t, info)
	refs, err := a.ResolveGames(context.Background(), srv.URL+"/shougi/asahicup_live/")
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 {
		t.Fatalf("refs = %+v", refs)
	}
	if refs[0].ID != "697ae0c278f23b5282104e60" || refs[0].Err != nil {
		t.Errorf("refs[0] = %+v", refs[0])
	}
	if refs[1].ID != "" || refs[1].Err == nil || !strings.Contains(refs[1].Err.Error(), "決勝 甲野一郎二冠") {
		t.Errorf("refs[1] = %+v", refs[1])
	}
}

// .kif の URL・棋譜 ID はその 1 局だけ(ページへは行かない)。
func TestAsahiResolveGamesSingle(t *testing.T) {
	a, srv, _ := newAsahiServer(t, asahiInfo)
	for _, in := range []string{srv.URL + "/shougi/assets/kifu/" + asahiFinalID + ".kif", asahiFinalID} {
		refs, err := a.ResolveGames(context.Background(), in)
		if err != nil {
			t.Fatal(err)
		}
		if len(refs) != 1 || refs[0].ID != asahiFinalID {
			t.Errorf("%s: refs = %+v", in, refs)
		}
	}
}
