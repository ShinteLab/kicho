package scrape

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/ShinteLab/core/kifu"
)

// Asahi は朝日新聞デジタルの将棋の中継(朝日杯将棋オープン戦など。digital.asahi.com/shougi/…)を扱う。
//
// **スクレイピングではない。** 朝日は終局した棋譜を `.kif`(UTF-8)のまま置いているので、
// 取りに行くのはその `.kif` で、中身は原本のまま扱う(連盟と同じ)。
//
// 中継ページは 1 ページに**複数の対局**を並べる(決勝・準決勝の 3 局など)。棋譜は HTML に
// 書かれておらず、ページの JS(Vue)が対局の一覧(JSON)を読んで、選んだ対局の `.kif` を表示する。
// 取得・保存・更新は **1 局ずつ**:
//
//   - `source_id` は朝日の棋譜 ID(`697ae0c59a8e5b0ee9e2bb95`。`.kif` のファイル名)
//   - 中継ページの URL からは、ページを開いたときに表示される開催日の局を全部取れる(`ResolveGames`。
//     `kicho.Fetcher.FetchAll`)。1 局だけなら表示される対局(`ResolveID`。一覧の最後の開催日の
//     `selected`。ページの JS と同じ選び方)
//
// 壊れやすい点(サイトの作りに依存している):
//
//   - 対局の一覧の在り処はページの JS の `axios.get('/shougi/assets/json/{回}_kifu_info_all.json')`
//     (`asahiInfoPattern`)。⚠️ **ファイル名は回ごとに変わる**(`asahicup_19th_…`)ので決め打ちしない
//   - 一覧の形(`asahiInfoGroup`)と、表示する開催日・対局の選び方(`asahiShownEvent`)
//   - ⚠️ **対局中(`game_kifu_status` が `live`)の棋譜は朝日のサイトに無い。** ページは別のサービス
//     (kif.mken.io。ページに API キーが書かれている)から取っている。kicho はそれを使わない
//     (他社のサービスのキーを借りることになるため)。対局中の対局はエラーにする
type Asahi struct {
	Client *http.Client
	// BaseURL は `.kif` の取得元(テストで差し替える)。既定は AsahiBaseURL。
	BaseURL string
	// MinInterval は同じ棋譜を取りに行く最短の間隔(内側なら前の結果を返す。`MinFetchInterval`)。
	// 0 なら毎回取りに行く。`NewXxx` は MinFetchInterval を入れる(構造体を直接作ると 0)。
	MinInterval time.Duration

	recent recent[*LiveKifu]
}

// AsahiBaseURL は朝日新聞デジタルの基点。
const AsahiBaseURL = "https://digital.asahi.com"

// asahiKifuDir は `.kif` が置かれている場所。
const asahiKifuDir = "/shougi/assets/kifu/"

// NewAsahi は既定の HTTP クライアントを持つ Asahi を返す。
func NewAsahi() *Asahi {
	return &Asahi{Client: &http.Client{Timeout: 30 * time.Second}, MinInterval: MinFetchInterval}
}

func (s *Asahi) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return http.DefaultClient
}

func (s *Asahi) base() string {
	if s.BaseURL != "" {
		return strings.TrimSuffix(s.BaseURL, "/")
	}
	return AsahiBaseURL
}

// KifuURL は棋譜 ID から `.kif` の URL を組み立てる。
//
// 保存した棋譜の諸元(`source_url`)にもこれを使う。中継ページは回ごとに中身が入れ替わり、
// 対局ごとのページも無いので、**あとから開いて同じ棋譜に辿り着けるのは `.kif` の URL だけ**。
func (s *Asahi) KifuURL(id string) string {
	return s.base() + asahiKifuDir + url.PathEscape(id) + ".kif"
}

// IsAsahiURL は朝日新聞デジタルの将棋のページ(`digital.asahi.com/shougi/…`)の URL かどうかを返す。
// 取得タブの入力をどの取得元に回すかの判定に使う。
//
// ⚠️ **`www.asahi.com` は含めないこと。** 同じパス(`/shougi/asahicup_live/`)に第11回(2018 年)の
// 古い中継ページが残っていて、作りも `.kif` の置き場所も違う。あちらは汎用の URL の口
// (HTML から `.kif` へのリンクを辿る)に回す。
func IsAsahiURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), "digital.asahi.com") && strings.HasPrefix(u.Path, "/shougi/")
}

// asahiIDPattern は朝日の棋譜 ID の形(`.kif` のファイル名。今は 24 桁の 16 進)。
// 形を決め打ちしすぎないよう、パスに使える文字だけを見る。
var asahiIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ResolveID は入力を朝日の棋譜 ID に解決する。
//
// 受け付けるのは次の3つ。
//
//   - 中継ページの URL     https://digital.asahi.com/shougi/asahicup_live/
//     → ページを開いたときに表示される対局(`asahiShownEvent` → `selected`)。
//     **その日の局を全部取るなら `ResolveGames`**
//   - .kif の URL          https://digital.asahi.com/shougi/assets/kifu/{ID}.kif
//   - 棋譜 ID そのもの     697ae0c59a8e5b0ee9e2bb95
func (s *Asahi) ResolveID(ctx context.Context, input string) (string, error) {
	in := strings.TrimSpace(input)
	if in == "" {
		return "", fmt.Errorf("URL または棋譜 ID を入力してください")
	}
	if !strings.HasPrefix(in, "http://") && !strings.HasPrefix(in, "https://") {
		return asahiCheckID(in)
	}

	u, err := url.Parse(in)
	if err != nil {
		return "", fmt.Errorf("URL の形式が不正です: %w", err)
	}
	if id, ok := asahiIDFromKifuPath(u.Path); ok {
		return id, nil
	}

	// 中継ページ。ページの JS が読む対局の一覧から、表示される対局を決める。
	ev, err := s.loadShownEvent(ctx, u)
	if err != nil {
		return "", err
	}
	g, err := ev.selected()
	if err != nil {
		return "", err
	}
	return g.kifuID()
}

// AsahiGameRef は中継ページに並ぶ 1 局(`ResolveGames`)。
type AsahiGameRef struct {
	// ID は朝日の棋譜 ID。取れない局(Err がある)は空。
	ID string
	// Label は人が見分けるための名前("決勝 伊藤匠二冠 − 藤井聡太名人・竜王")。一覧から作る。
	Label string
	// Err は取れない理由(対局中など)。
	Err error
}

// ResolveGames は入力が指す局を全部返す。
//
//   - 中継ページの URL → **ページを開いたときに表示される開催日の局を全部**(ページに並ぶ順)。
//     不戦などで棋譜の無い局(`disabled`)はページも選べないので入れない。
//     対局中の局は Err 付きで入れる(取れないことを使う側が出せるように)
//   - .kif の URL・棋譜 ID → その 1 局(`ResolveID` と同じ)
func (s *Asahi) ResolveGames(ctx context.Context, input string) ([]AsahiGameRef, error) {
	in := strings.TrimSpace(input)
	if strings.HasPrefix(in, "http://") || strings.HasPrefix(in, "https://") {
		u, err := url.Parse(in)
		if err != nil {
			return nil, fmt.Errorf("URL の形式が不正です: %w", err)
		}
		if _, ok := asahiIDFromKifuPath(u.Path); !ok {
			ev, err := s.loadShownEvent(ctx, u)
			if err != nil {
				return nil, err
			}
			var refs []AsahiGameRef
			for _, g := range ev.Games {
				if g.DispStatus == "disabled" {
					continue
				}
				id, err := g.kifuID()
				refs = append(refs, AsahiGameRef{ID: id, Label: g.label(), Err: err})
			}
			if len(refs) == 0 {
				return nil, fmt.Errorf("中継ページに対局がありません(%s)", ev.EventID)
			}
			return refs, nil
		}
	}
	id, err := s.ResolveID(ctx, in)
	if err != nil {
		return nil, err
	}
	return []AsahiGameRef{{ID: id}}, nil
}

// loadShownEvent は中継ページから対局の一覧を辿り、ページを開いたときに表示される開催日を返す。
func (s *Asahi) loadShownEvent(ctx context.Context, page *url.URL) (asahiInfoEvent, error) {
	b, err := getBytes(ctx, s.client(), page.String())
	if err != nil {
		return asahiInfoEvent{}, err
	}
	m := asahiInfoPattern.FindSubmatch(b)
	if m == nil {
		return asahiInfoEvent{}, fmt.Errorf("朝日新聞の中継ページではありません(対局の一覧が見つかりません): %s", page)
	}
	infoURL, err := page.Parse(string(m[1]))
	if err != nil {
		return asahiInfoEvent{}, fmt.Errorf("対局の一覧の URL が不正です: %w", err)
	}
	b, err = getBytes(ctx, s.client(), infoURL.String())
	if err != nil {
		return asahiInfoEvent{}, err
	}
	var groups []asahiInfoGroup
	if err := json.Unmarshal(b, &groups); err != nil {
		return asahiInfoEvent{}, fmt.Errorf("対局の一覧を読めません: %w", err)
	}
	return asahiShownEvent(groups)
}

// asahiInfoPattern は中継ページの `axios.get('/shougi/assets/json/asahicup_19th_kifu_info_all.json')` を拾う。
var asahiInfoPattern = regexp.MustCompile(`["'](/shougi/assets/json/[^"']+_kifu_info_all\.json)["']`)

// asahiIDFromKifuPath は "/shougi/assets/kifu/{ID}.kif" から棋譜 ID を取り出す。
func asahiIDFromKifuPath(p string) (string, bool) {
	if !strings.HasPrefix(p, asahiKifuDir) || !strings.HasSuffix(strings.ToLower(p), ".kif") {
		return "", false
	}
	id := strings.TrimPrefix(p, asahiKifuDir)
	id = id[:len(id)-len(".kif")]
	if !asahiIDPattern.MatchString(id) {
		return "", false
	}
	return id, true
}

func asahiCheckID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if !asahiIDPattern.MatchString(id) {
		return "", fmt.Errorf("朝日新聞の棋譜 ID ではありません: %q", id)
	}
	return id, nil
}

// asahiInfoGroup は対局の一覧(`*_kifu_info_all.json`)の 1 棋戦分。
// 一覧は「棋戦 → 開催日 → 対局」の 3 段で、ページの JS もこの順に辿る。
type asahiInfoGroup struct {
	GroupID string           `json:"event_group_id"`
	Disp    string           `json:"event_group_disp"` // "1" なら表示する
	Events  []asahiInfoEvent `json:"event_list"`
}

// asahiInfoEvent は対局の一覧の 1 開催日分(ページに一度に並ぶ局)。
type asahiInfoEvent struct {
	EventID string          `json:"event_id"`
	Disp    string          `json:"event_disp"` // "1" なら表示する
	Games   []asahiInfoGame `json:"event_game_list"`
}

// asahiInfoGame は対局の一覧の 1 局分(使う欄だけ)。
type asahiInfoGame struct {
	GameID string `json:"game_id"`
	// DispStatus は "selected"(ページを開いたときに表示する)・"1"・"disabled"(不戦など)。
	DispStatus string `json:"game_disp_status"`
	// KifuStatus は "fixed"(終局して朝日に .kif がある)か "live"(対局中。別のサービスにある)。
	KifuStatus string `json:"game_kifu_status"`
	// Kifu は棋譜 ID。**指し直しがあると複数になり、最後が最新**(ページもそれを表示する)。
	Kifu []string `json:"game_kifu"`
	// Name は ["第19回", "朝日杯将棋オープン戦", "決勝"]。Player は ["伊藤", "匠", "二冠", "○"]。
	// 名前(`label`)を作るためだけに使う(対局者などの諸元は .kif から取る)。
	Name    []string `json:"game_name"`
	PlayerA []string `json:"game_player_a"`
	PlayerB []string `json:"game_player_b"`
}

// label は人が見分けるための名前("決勝 伊藤匠二冠 − 藤井聡太名人・竜王")。
func (g asahiInfoGame) label() string {
	player := func(p []string) string {
		if len(p) > 3 {
			p = p[:3] // 勝敗の ○● は落とす
		}
		return strings.Join(p, "")
	}
	var parts []string
	if len(g.Name) > 0 {
		parts = append(parts, g.Name[len(g.Name)-1])
	}
	if a, b := player(g.PlayerA), player(g.PlayerB); a != "" && b != "" {
		parts = append(parts, a+" − "+b)
	}
	if len(parts) == 0 {
		return g.GameID
	}
	return strings.Join(parts, " ")
}

// asahiShownEvent はページを開いたときに表示される開催日を返す。
//
// ページの JS と同じ選び方: 表示する棋戦の最後 → 表示する開催日の最後。
func asahiShownEvent(groups []asahiInfoGroup) (asahiInfoEvent, error) {
	for i := len(groups) - 1; i >= 0; i-- {
		if groups[i].Disp != "1" {
			continue
		}
		evs := groups[i].Events
		for j := len(evs) - 1; j >= 0; j-- {
			if evs[j].Disp == "1" {
				return evs[j], nil
			}
		}
		return asahiInfoEvent{}, fmt.Errorf("中継ページに表示する開催日がありません(%s)", groups[i].GroupID)
	}
	return asahiInfoEvent{}, fmt.Errorf("中継ページに表示する棋戦がありません")
}

// selected はページを開いたときに表示される対局を返す(`selected` の最後。ページの JS と同じ)。
func (ev asahiInfoEvent) selected() (asahiInfoGame, error) {
	for k := len(ev.Games) - 1; k >= 0; k-- {
		if ev.Games[k].DispStatus == "selected" {
			return ev.Games[k], nil
		}
	}
	return asahiInfoGame{}, fmt.Errorf("中継ページに表示する対局がありません(%s)", ev.EventID)
}

// kifuID は対局の最新の棋譜 ID を返す。
func (g asahiInfoGame) kifuID() (string, error) {
	if g.KifuStatus == "live" {
		return "", fmt.Errorf("対局中の棋譜は朝日新聞のサイトに置かれていないため取得できません(終局後に取り直してください): %s", g.label())
	}
	if len(g.Kifu) == 0 {
		return "", fmt.Errorf("この対局には棋譜がありません: %s", g.label())
	}
	last := strings.TrimSpace(g.Kifu[len(g.Kifu)-1])
	// ページの JS は "/shougi/" で始まる値をパスとして扱う。.kif の置き場所ならそこから ID を取る。
	if strings.HasPrefix(last, "/") {
		if id, ok := asahiIDFromKifuPath(last); ok {
			return id, nil
		}
		return "", fmt.Errorf("対応していない棋譜の置き場所です: %s", last)
	}
	return asahiCheckID(last)
}

// FetchGame は棋譜 ID から 1 局分を取得する。
//
// 同じ棋譜は `MinInterval` の内側なら前の結果を返す。
//
// ⚠️ 返す値は `MinInterval` の内側の呼び出しで共有される。**書き換えないこと。**
func (s *Asahi) FetchGame(ctx context.Context, id string) (*LiveKifu, error) {
	id, err := asahiCheckID(id)
	if err != nil {
		return nil, err
	}
	return s.recent.do(ctx, s.MinInterval, id, func(ctx context.Context) (*LiveKifu, error) {
		return s.fetchGame(ctx, id)
	})
}

func (s *Asahi) fetchGame(ctx context.Context, id string) (*LiveKifu, error) {
	b, err := getBytes(ctx, s.client(), s.KifuURL(id))
	if err != nil {
		return nil, err
	}
	if LooksLikeHTML(b) {
		return nil, fmt.Errorf("棋譜(.kif)ではなく HTML が返りました: %s", s.KifuURL(id))
	}
	text, encoding, err := DecodeKIF(b)
	if err != nil {
		return nil, err
	}
	doc, err := kifu.Parse(text)
	if err != nil {
		return nil, fmt.Errorf("asahi %s: %w", id, err)
	}
	return &LiveKifu{SourceID: id, KIF: text, Encoding: encoding, Doc: doc}, nil
}

// FetchKifu は棋譜 ID から KIF 本文だけを返す(HTTP のライブ経路用)。
func (s *Asahi) FetchKifu(ctx context.Context, id string) (string, error) {
	g, err := s.FetchGame(ctx, id)
	if err != nil {
		return "", err
	}
	return g.KIF, nil
}
