package kicho

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/ShinteLab/core/kifu"
	"github.com/ShinteLab/kicho/scrape"
	"github.com/ShinteLab/kicho/store"
)

// maxKifuBytes は取り込む KIF の上限。棋譜1局は大きくても数十 KB なので、
// 誤って巨大なファイルや HTML を掴んだときに落とすための保険。
const maxKifuBytes = scrape.MaxKifuBytes

// 文字コードの記録に使う名前。実体は scrape 側(取得元と共通)。
const (
	EncodingUTF8     = scrape.EncodingUTF8
	EncodingShiftJIS = scrape.EncodingShiftJIS
)

// DecodeKIF は棋譜のバイト列を UTF-8 文字列にし、元の文字コード名を返す。
// 判別は取得元と共通なので scrape に置いてある。
func DecodeKIF(b []byte) (text, encoding string, err error) { return scrape.DecodeKIF(b) }

// ImportKIF は KIF テキストを解析して保存する。
//
// 取り込みは毎回新しい棋譜として登録する（同じものを貼り直せば2件になる）。
// スクレイピング経由と違い、取得元での一意な ID が無いため。
func (l *Library) ImportKIF(ctx context.Context, text string) (store.Record, error) {
	return l.importDocument(ctx, text, store.SourcePaste, "", EncodingUTF8)
}

// ImportKIFWithEncoding は**文字コードを判別済みの本文**を、元の文字コードを記録して保存する
// （2026-11-15。ファイルから読んだ棋譜。読むのは使う側で、判別は `DecodeKIF`）。
//
// text は UTF-8 に寄せた本文、encoding は元の文字コード（`EncodingUTF8` / `EncodingShiftJIS`）。
// それ以外は `ImportKIF` と同じ（取得元は貼り付け・登録のたびに新しい棋譜）。
//
// ⚠️ **知らない文字コードはエラー**（黙って utf-8 にしない）。文字コードは原本が何だったかの記録なので、
// 取り違えた値を残すくらいなら断る。
func (l *Library) ImportKIFWithEncoding(ctx context.Context, text, encoding string) (store.Record, error) {
	switch encoding {
	case EncodingUTF8, EncodingShiftJIS:
	default:
		return store.Record{}, fmt.Errorf("kicho: 知らない文字コードです: %q", encoding)
	}
	return l.importDocument(ctx, text, store.SourcePaste, "", encoding)
}

// SaveOwn は**利用側が自分で起こした棋譜**を保存する（2026-12-08。`store.SourceOwn`）。
//
// sourceID は利用側が振る（ikkyoku なら検討の id）。**同じ sourceID なら保存し直しても
// 増えず、同じ ID のまま中身が更新される**（`Save` と同じ upsert）。対局の途中で保存し、
// 続きを起こしてから保存し直す使い方のための口で、`ImportKIF`（毎回新しい棋譜）とはそこが違う。
//
// 解析と本文の扱いは貼り付けと同じ（本文は原本のまま・手数とエラーの印は本文から）。
// ⚠️ **終局していなくてよい**（途中の棋譜をそのまま入れる。終局印が無ければ一覧で「未」になるだけ）。
func (l *Library) SaveOwn(ctx context.Context, sourceID, text string) (store.Record, error) {
	sourceID = strings.TrimSpace(sourceID)
	if sourceID == "" {
		return store.Record{}, fmt.Errorf("%w: 自分の棋譜の ID が空です", ErrNoInput)
	}
	return l.saveDocument(ctx, text, store.SourceOwn, sourceID, "", EncodingUTF8)
}

// ImportURL は URL から KIF を取得して保存する。
//
// スクレイピングではなく、URL の中身をそのまま KIF として読む。
// 他サイトの .kif ファイルや、別の kicho の /kifu/{id} を取り込める。
// 棋譜中継ページ(HTML)の URL を渡した場合はそこから .kif を辿る。
//
// ⚠️ **同じ URL を取り込み直しても増えない。** 取得も ID の決め方も
// `fetchURL` に寄せて `Save` を通すので、`(source, source_id)` の upsert に乗る
// （`importDocument` を通すと登録のたびに UUID が振られて別の棋譜として増える）。
func (l *Library) ImportURL(ctx context.Context, rawURL string) (store.Record, error) {
	got, err := l.fetchURL(ctx, rawURL)
	if err != nil {
		return store.Record{}, err
	}
	return l.Save(ctx, got)
}

// FetchKIFFromURL は URL から棋譜テキストを取得する（保存はしない）。
// 本文は UTF-8 に寄せ、元の文字コード名も返す。
//
// .kif が返ってくればそのまま読む。HTML（棋譜中継ページ）が返ってきた場合だけ、
// そこに書かれている .kif の URL を辿って取り直す（`scrape.KifURLFromHTML`）。
// 中継ページの URL をそのまま貼れるようにするためで、
// **ページから対局内容を読み取っているわけではない**（取り込むのは .kif の原本）。
//
// なお、**日本将棋連盟の中継（live.shogi.or.jp）は取得タブで扱う。**
// 対局中に随時更新されるため、カードとして積んで「更新」で取り直せる側に置いてある。
// ここを通るのは終局後の .kif を単発で取り込む場合など。
func (f *Fetcher) FetchKIFFromURL(ctx context.Context, rawURL string) (text, encoding string, err error) {
	u, err := parseHTTPURL(rawURL)
	if err != nil {
		return "", "", err
	}

	b, err := fetchLimited(ctx, u)
	if err != nil {
		return "", "", err
	}
	if scrape.LooksLikeHTML(b) {
		kifURL, err := scrape.KifURLFromHTML(u, b)
		if err != nil {
			return "", "", err
		}
		if b, err = fetchLimited(ctx, kifURL); err != nil {
			return "", "", err
		}
	}
	return DecodeKIF(b)
}

// parseHTTPURL は入力を http/https の URL として読む。
func parseHTTPURL(rawURL string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return nil, fmt.Errorf("URL の形式が不正です: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("http/https の URL を指定してください: %s", rawURL)
	}
	return u, nil
}

// fetchLimited は URL の中身を maxKifuBytes まで読む。
func fetchLimited(ctx context.Context, u *url.URL) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("取得に失敗しました: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("取得に失敗しました（HTTP %d）: %s", resp.StatusCode, u)
	}
	return scrape.ReadLimited(resp.Body)
}

// ParseKIF は KIF テキストを解析する（保存はしない。取り込み前の確認用）。
func ParseKIF(text string) (kifu.Document, error) {
	return kifu.Parse(text)
}

// importDocument は棋譜テキストを解析してメタデータを取り出し、
// **本文は原本のまま**保存する。
//
// ⚠️ **通るのは貼り付け（paste）だけ**。URL からの取り込みは
// `fetchURL` + `Save` を通る（あちらは URL を鍵にできるので増えない）。
// **ここへ url を戻さないこと。**
//
// 解析結果（棋戦名・対局者・日付・手数・終局）は一覧と検索のために使うだけで、
// 本文は整形し直さない。整形すると変化・コメント・不成などの情報が落ちるため。
func (l *Library) importDocument(ctx context.Context, text, source, sourceURL, encoding string) (store.Record, error) {
	// 取得元での一意な ID が無いので毎回新しく振る（登録のたびに別の棋譜になる）。
	return l.saveDocument(ctx, text, source, uuid.NewString(), sourceURL, encoding)
}

// saveDocument は `importDocument` と `SaveOwn` の中身（ID を呼ぶ側が決める）。
func (l *Library) saveDocument(ctx context.Context, text, source, sourceID, sourceURL, encoding string) (store.Record, error) {
	doc, kf, err := parseImportable(text)
	if err != nil {
		return store.Record{}, err
	}
	moves, errorMove, errText := inspectBody(text)

	return l.store.Save(ctx, store.Game{
		Source:    source,
		SourceID:  sourceID,
		SourceURL: sourceURL,
		Event:     doc.Event,
		Handicap:  doc.Handicap,
		Place:     doc.Place,
		Black:     doc.Black,
		White:     doc.White,
		StartedAt: doc.StartedAt,
		EndMark:   doc.EndMark(),
		Moves:     moves,
		ErrorMove: errorMove,
		Error:     errText,

		Body:     text, // 原本そのまま（CSA なら CSA のまま）
		Format:   string(kf),
		Encoding: encoding,
	})
}
