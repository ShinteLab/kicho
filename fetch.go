package kicho

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/ShinteLab/core/kifu"

	"github.com/ShinteLab/kicho/format"
	"github.com/ShinteLab/kicho/scrape"
	"github.com/ShinteLab/kicho/store"
)

// Fetcher は棋譜を取ってくる側だけを切り出したもの（**DB を持たない**）。
//
// ⚠️ **DB と切り離してあるのが要点**。取得は store を 1 度も触らないので、
// `Library` のメソッドにすると `kicho.Open`（＝DB を開く）を通らないと呼べなくなる。
// 利用側（ikkyoku）は「棚が開けていなくても URL の棋譜は解析できる」という
// 約束を持っているので、**DB が開けないことと取得できないことを繋げてはいけない。**
//
// `Library` はこれを埋め込んでいるので、`Library.Fetch` なども呼べる。
type Fetcher struct {
	yomiuri   *scrape.Yomiuri
	shogilive *scrape.ShogiLive
	shogidb2  *scrape.ShogiDB2
	fuwalete  *scrape.Fuwalete
	asahi     *scrape.Asahi
}

// NewFetcher は取得だけを行う Fetcher を作る（DB は要らない）。
//
// opts で同じ棋譜を取りに行く間隔を変えられる（`WithMinFetchInterval`。既定 10 秒）。
func NewFetcher(opts ...Option) *Fetcher {
	o := applyOptions(opts)
	f := &Fetcher{
		yomiuri:   scrape.NewYomiuri(),
		shogilive: scrape.NewShogiLive(),
		shogidb2:  scrape.NewShogiDB2(),
		fuwalete:  scrape.NewFuwalete(),
		asahi:     scrape.NewAsahi(),
	}
	// ⚠️ 取得元を足したらここにも足すこと（足し忘れるとその取得元だけ既定の間隔のまま）。
	f.yomiuri.MinInterval = o.minFetchInterval
	f.shogilive.MinInterval = o.minFetchInterval
	f.shogidb2.MinInterval = o.minFetchInterval
	f.fuwalete.MinInterval = o.minFetchInterval
	f.asahi.MinInterval = o.minFetchInterval
	return f
}

// MinFetchInterval は同じ棋譜を中継サイトへ取りに行く最短の間隔（0 なら毎回取りに行く）。
func (f *Fetcher) MinFetchInterval() time.Duration { return f.fuwalete.MinInterval }

// Fetch は棋譜を 1 局取得する（**保存はしない**）。
//
// ⚠️ **使う側の「取得」は FetchAll を呼ぶこと。** 1 ページに複数の対局を並べる中継
// （朝日新聞）の URL を渡すと、ここでは表示される 1 局しか返らない。
//
// 取得元は入力から判別する。**判別はここだけが知っていること**で、
// 呼び出し側に「どのサイトならどちら」を書かせない。
//
//   - live.shogi.or.jp の URL  → 日本将棋連盟の棋譜中継
//   - shogidb2.com の URL      → 将棋DB2
//   - fuwalete.com の URL      → ふわりと将棋の棋譜速報
//   - digital.asahi.com/shougi/ の URL → 朝日新聞の中継（中継ページなら表示される 1 局）
//   - yomiuri.co.jp の URL     → 読売（竜王戦）
//   - それ以外の http(s) URL   → **その中身を .kif として読む**（HTML なら辿る）
//   - URL でない文字列         → 読売の棋譜 ID
//
// ⚠️ **「それ以外の URL」を読売として解決しないこと。** 読売に回すと
// **他サイトの .kif の URL が「読売の棋譜 ID」扱いになり、意味の分からない
// エラーで落ちる。** 利用側も「.kif は別の口」という 2 つ目の入力欄が要るようになる。
//
// 対局中の棋譜も取得できる（その場合 Finished は false）。
// **手数 0（対局前）はエラーではない** —— 中継は対局開始前から棋譜を置いている。
func (f *Fetcher) Fetch(ctx context.Context, input string) (Fetched, error) {
	in := strings.TrimSpace(input)
	if in == "" {
		return Fetched{}, ErrNoInput
	}

	if scrape.IsShogiLiveURL(in) {
		id, err := f.shogilive.ResolveID(ctx, in)
		if err != nil {
			return Fetched{}, err
		}
		return f.fetchShogiLive(ctx, id)
	}
	// ⚠️ **汎用の URL より先に振り分けること。** 将棋DB2 のページは HTML で、
	// .kif へのリンクも持たないので、汎用の口に落ちると「KIF ではない」で終わる。
	if scrape.IsShogiDB2URL(in) {
		id, err := scrape.ShogiDB2GameID(in)
		if err != nil {
			return Fetched{}, err
		}
		return f.fetchShogiDB2(ctx, id)
	}
	// ⚠️ ふわりと将棋も記事(HTML)なので、汎用の URL より先に振り分ける。
	if scrape.IsFuwaleteURL(in) {
		slug, err := scrape.FuwaleteSlug(in)
		if err != nil {
			return Fetched{}, err
		}
		return f.fetchFuwalete(ctx, slug)
	}
	// ⚠️ 朝日の中継ページも HTML（棋譜は JS が別に読む）なので、汎用の URL より先に振り分ける。
	// .kif の URL もこちらに回す（取得元を url ではなく asahi にして、カード・保存の扱いを揃える）。
	if scrape.IsAsahiURL(in) {
		id, err := f.asahi.ResolveID(ctx, in)
		if err != nil {
			return Fetched{}, err
		}
		return f.fetchAsahi(ctx, id)
	}
	// 中継として知っているサイト以外の URL は、中身をそのまま棋譜として読む。
	if isHTTPURL(in) && !scrape.IsYomiuriURL(in) {
		return f.fetchURL(ctx, in)
	}

	id, err := f.resolveRyuohInput(ctx, in)
	if err != nil {
		return Fetched{}, err
	}
	return f.fetchRyuoh(ctx, id)
}

// FetchedAll は FetchAll の結果。
type FetchedAll struct {
	// Games は取れた棋譜（ページに並ぶ順）。1 局ずつ Fetch で取ったものと同じ形で、
	// 更新（Refresh）・保存（Save）・追跡（Watch）も 1 局ずつ。
	Games []Fetched
	// Skipped は取れなかった局と理由（"決勝 伊藤匠二冠 − 藤井聡太名人・竜王: 対局中の棋譜は…"）。
	// 1 ページに複数局を並べる中継で、対局中などで取れなかった局。**取れた局があればエラーにしない。**
	Skipped []string
}

// FetchAll は入力が指す棋譜を全部取る（**保存はしない**）。
//
// 1 ページに複数の対局を並べる中継（朝日新聞の中継ページ）なら、ページに並ぶ局を全部取る
// （ページを開いたときに表示される開催日の局。決勝・準決勝の 3 局など）。
// それ以外の入力は Fetch と同じ 1 局。**使う側の「取得」はこちらを呼べば、どの入力でも同じに扱える。**
//
// 取れなかった局は Skipped に理由を残し、取れた局があればエラーにしない。
// 1 局も取れなければエラー。サイトへは 1 局ずつ順に取りに行く（同時に投げない）。
func (f *Fetcher) FetchAll(ctx context.Context, input string) (FetchedAll, error) {
	in := strings.TrimSpace(input)
	if !scrape.IsAsahiURL(in) {
		got, err := f.Fetch(ctx, in)
		if err != nil {
			return FetchedAll{}, err
		}
		return FetchedAll{Games: []Fetched{got}}, nil
	}

	refs, err := f.asahi.ResolveGames(ctx, in)
	if err != nil {
		return FetchedAll{}, err
	}
	var all FetchedAll
	for _, r := range refs {
		if r.Err != nil {
			all.Skipped = append(all.Skipped, r.Err.Error())
			continue
		}
		got, err := f.fetchAsahi(ctx, r.ID)
		if err != nil {
			// ⚠️ 呼び出し側の取り消し・期限切れは局の事情ではないので、残りを「取れなかった」にしない。
			if ctx.Err() != nil {
				return FetchedAll{}, ctx.Err()
			}
			label := r.Label
			if label == "" {
				label = r.ID
			}
			all.Skipped = append(all.Skipped, label+": "+err.Error())
			continue
		}
		all.Games = append(all.Games, got)
	}
	if len(all.Games) == 0 {
		return FetchedAll{}, fmt.Errorf("取れる対局がありません: %s", strings.Join(all.Skipped, " / "))
	}
	return all, nil
}

// Refresh は取得済みの棋譜を取り直す（**保存はしない**）。
//
// 入力欄からの Fetch と違って**取得元が分かっている**ので、判別も
// 中継ページ → 棋譜 ID の往復も挟まらず、棋譜 ID で直接取りに行く。
//
// 保存は画面の内容をそのまま書き込む（Save はサイトへ取りに行かない）ので、
// **対局中に取ったものを後で保存するなら先にここを通す。**
// そうしないと取得した時点の古い棋譜が入る。
//
// ⚠️ **url も取り直せる**。あちらの sourceID は**取得に使った
// URL そのもの**（`sourceIDForURL`）なので、もう一度そこへ行けばよい。
// **paste だけが取り直せない**（取得元が無い）。
func (f *Fetcher) Refresh(ctx context.Context, source, sourceID string) (Fetched, error) {
	if strings.TrimSpace(sourceID) == "" {
		return Fetched{}, fmt.Errorf("%w: 取得元の棋譜 ID が空です", ErrNoInput)
	}
	switch source {
	case store.SourceShogiLive:
		return f.fetchShogiLive(ctx, sourceID)
	case store.SourceShogiDB2:
		return f.fetchShogiDB2(ctx, sourceID)
	case store.SourceFuwalete:
		return f.fetchFuwalete(ctx, sourceID)
	case store.SourceAsahi:
		return f.fetchAsahi(ctx, sourceID)
	case store.SourceYomiuri, "":
		return f.fetchRyuoh(ctx, sourceID)
	case store.SourceURL:
		return f.fetchURL(ctx, sourceID)
	default:
		// paste・derived・own は取得元が無いので取り直せない（`refetchable`）。
		return Fetched{}, fmt.Errorf("%w: %s", ErrUnsupportedSource, source)
	}
}

// PreviewKIF は KIF テキストを解析して内容を返す（**保存はしない**）。
// 取り込み前に画面へ出すためのもので、ImportKIF と同じ判定を通る。
func (f *Fetcher) PreviewKIF(text string) (Fetched, error) {
	doc, kf, err := parseImportable(text)
	if err != nil {
		return Fetched{}, err
	}
	return fromDocument(doc, kf, store.SourcePaste, "", text, EncodingUTF8), nil
}

// PreviewURL は URL から KIF を取得して解析する（**保存はしない**）。
//
// ⚠️ **中身は `fetchURL` と同じにしておくこと。** 別に組み立てると `SourceID` が
// 抜けやすく、**そのまま保存できない Fetched** を返すことになる。
func (f *Fetcher) PreviewURL(ctx context.Context, rawURL string) (Fetched, error) {
	return f.fetchURL(ctx, rawURL)
}

// fetchURL は URL の中身を .kif として読む（保存はしない）。
//
// ⚠️ **`SourceID` に URL を入れるのが要点。** `(source, source_id)` が upsert の
// 鍵なので、保存のたびに UUID を振ると**同じ URL を登録し直すたびに別の棋譜として
// 増え、取り直しもできない。** URL には URL 自体という自然な鍵があるので、それを使う。
func (f *Fetcher) fetchURL(ctx context.Context, rawURL string) (Fetched, error) {
	text, encoding, err := f.FetchKIFFromURL(ctx, rawURL)
	if err != nil {
		return Fetched{}, err
	}
	doc, kf, err := parseImportable(text)
	if err != nil {
		return Fetched{}, err
	}
	got := fromDocument(doc, kf, store.SourceURL, rawURL, text, encoding)
	got.SourceID = sourceIDForURL(rawURL)
	return got, nil
}

// sourceIDForURL は URL を「取得元での ID」に正規化する。
//
// **同じ棋譜を指す URL が同じ ID になれば、登録し直しても増えない。**
// 揃えるのはスキームとホストの大文字小文字・既定ポート・フラグメントだけで、
// **パスとクエリは触らない**（サイトによって意味が違うので、勝手に落とすと
// 別の棋譜が同じ ID になりうる）。
//
// ⚠️ **ハッシュにしないこと。** そのままの URL なら `Refresh` がこの値へ
// 取りに行けるし、DB を覗いたときに何の棋譜か読める。
func sourceIDForURL(raw string) string {
	in := strings.TrimSpace(raw)
	u, err := url.Parse(in)
	if err != nil {
		return in
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if (u.Scheme == "http" && u.Port() == "80") || (u.Scheme == "https" && u.Port() == "443") {
		u.Host = u.Hostname()
	}
	u.Fragment = ""
	u.RawFragment = ""
	return u.String()
}

// isHTTPURL は http(s) の URL らしいかを返す（棋譜 ID との見分け）。
func isHTTPURL(in string) bool {
	return strings.HasPrefix(in, "http://") || strings.HasPrefix(in, "https://")
}

// fetchRyuoh は読売のペイロードから KIF を組み立てる（保存はしない）。
func (f *Fetcher) fetchRyuoh(ctx context.Context, id string) (Fetched, error) {
	g, err := f.yomiuri.FetchGame(ctx, id)
	if err != nil {
		return Fetched{}, err
	}
	return fromYomiuri(g), nil
}

// fetchShogiLive は連盟の中継から .kif を取る（保存はしない）。
func (f *Fetcher) fetchShogiLive(ctx context.Context, id string) (Fetched, error) {
	g, err := f.shogilive.FetchGame(ctx, id)
	if err != nil {
		return Fetched{}, err
	}
	return f.fromShogiLive(g), nil
}

// fetchShogiDB2 は将棋DB2 の構造化データから KIF を組み立てる（保存はしない）。
func (f *Fetcher) fetchShogiDB2(ctx context.Context, id string) (Fetched, error) {
	g, err := f.shogidb2.FetchGame(ctx, id)
	if err != nil {
		return Fetched{}, err
	}
	return f.fromShogiDB2(g), nil
}

// fetchFuwalete はふわりと将棋の記事から KIF を組み立てる（保存はしない）。
func (f *Fetcher) fetchFuwalete(ctx context.Context, slug string) (Fetched, error) {
	g, err := f.fuwalete.FetchGame(ctx, slug)
	if err != nil {
		return Fetched{}, err
	}
	return f.fromFuwalete(g), nil
}

// fetchAsahi は朝日新聞の中継から .kif を取る（保存はしない）。
func (f *Fetcher) fetchAsahi(ctx context.Context, id string) (Fetched, error) {
	g, err := f.asahi.FetchGame(ctx, id)
	if err != nil {
		return Fetched{}, err
	}
	return f.fromAsahi(g), nil
}

// resolveRyuohInput は入力（対局ページ URL / 棋譜ビューア URL / 棋譜 ID）を
// 読売の棋譜 ID に解決する。
func (f *Fetcher) resolveRyuohInput(ctx context.Context, in string) (string, error) {
	if !isHTTPURL(in) {
		return in, nil // 棋譜 ID とみなす
	}
	// 棋譜ビューアの URL が直接貼られた場合はそこから ID を取る。
	if id, err := scrape.KifuIDFromViewerURL(in); err == nil {
		return id, nil
	}
	// 対局ページ URL → iframe を辿って棋譜 ID を得る。
	return f.yomiuri.FetchKifuID(ctx, in)
}

// parseImportable は取り込む前の棋譜（KIF / CSA / KI2）を解析し、形式も返す。
//
// **「指し手が 0 手」はエラーにしない**（対局前の中継棋譜は正当に存在する）。
// 棋譜かどうかはヘッダも指し手も取れなかったかどうかで判断する。
//
// **CSA も受ける**（2026-11-15）。見分けも読み取りも `core/kifu`（`IsCSA` / `ParseCSA`）。
// ⚠️ **本文は CSA のまま保存する**（形式は `format.CSA`。KIF に組み直さない ——
// 原本をそのまま持つのが kicho の約束で、KIF にしたいなら配るときに変換する）。
// ⚠️ **CSA の指し手が途中で読めなくても断らない**（`kifu.ErrCSAMoves`）。KIF の
// `Parse` も指し手の中身までは確かめないのと揃える。本文は原本のまま残るので何も失わない
// （手数などの一覧の値が読めたところまでになるだけ）。
//
// **KI2 も受ける**（2026-11-18）。本文は KI2 のまま（形式 `ki2`）。返す Document は
// 一覧に出すメタデータ用で、⚠️ **手数は `countMoves` で本文から数えること**（Document には
// 盤に当てられたところまでしか入らない）。
func parseImportable(text string) (kifu.Document, format.Format, error) {
	if strings.TrimSpace(text) == "" {
		return kifu.Document{}, "", ErrEmptyKifu
	}
	doc, f, err := parseKifu(text)
	if err != nil {
		return kifu.Document{}, "", err
	}
	empty := doc.Empty() && doc.Start == ""
	if f == format.KI2 {
		// 盤に当てられない手があると Document は空になりうるので、KI2 そのもので見る。
		k, _ := kifu.ParseKI2(text)
		empty = k.Empty() && k.Start == ""
	}
	if empty {
		return kifu.Document{}, "", ErrNotKifu
	}
	return doc, f, nil
}

// parseKifu は本文を形式を見分けて読む（CSA なら CSA、KI2 なら KI2、それ以外は KIF）。
//
// KI2 は盤に当てて KIF の Document にする（メタデータ用）。⚠️ 盤に当てられない手があっても
// 断らず、**原本に書かれた終局はそのまま EndMark() で見えるように**終局の手を足す
// （サイトが「投了」と書いているのに、誤記 1 つで対局中に見えると一覧が嘘になる）。
func parseKifu(text string) (kifu.Document, format.Format, error) {
	switch bodyFormat(text) {
	case format.KI2:
		k, err := kifu.ParseKI2(text)
		if err != nil {
			return kifu.Document{}, format.KI2, err
		}
		doc, _, err := k.KIF()
		if err != nil && !errors.Is(err, kifu.ErrKI2Move) {
			return kifu.Document{}, format.KI2, err
		}
		if err != nil && k.End != "" {
			doc.Moves = append(doc.Moves, kifu.Move{Num: len(doc.Moves) + 1, Name: k.End})
		}
		return doc, format.KI2, nil
	case format.CSA:
		doc, err := kifu.ParseCSA(text)
		if err != nil && !errors.Is(err, kifu.ErrCSAMoves) {
			return kifu.Document{}, format.CSA, err
		}
		return doc, format.CSA, nil
	}
	doc, err := kifu.Parse(text)
	return doc, format.KIF, err
}
