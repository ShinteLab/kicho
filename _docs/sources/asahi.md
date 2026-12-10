# 朝日新聞の中継の調査記録

取得の制約（壊すと困ること）は `scrape/AGENTS.md`。

## 調べたとき（2026-12-10）

第19回朝日杯将棋オープン戦（本戦〜決勝。全局終局済み）。

- 中継ページ `https://digital.asahi.com/shougi/asahicup_live/` はログインなしで開ける
  （`https://digital.asahi.com/shougi/meijin_live/` はログインに飛ばされる。名人戦は未確認）
- `http://www.asahi.com/shougi/asahicup_live/` は**別物**: 第11回（2018 年）の古い中継ページが残っていて、
  棋譜は `/shougi/asahicup_live/kifu/asahi201801130101_utf8_fixed.kif` の形でページに直接リンクされている。
  kicho は朝日として扱わず、汎用の URL の口（HTML から `.kif` を辿る）に回す
- 対局の一覧 `https://digital.asahi.com/shougi/assets/json/asahicup_19th_kifu_info_all.json` に
  第19回の本戦〜決勝の 15 局（不戦の 1 局を含む）が全部入っている。ページを開いたときに
  出るのはそのうち最後の開催日（2月11日の準決勝 2 局と決勝）
- `.kif` は UTF-8・CRLF。先頭は空行のあと `# --- 棋譜解説 V2.95 棋譜ファイル ---`。
  `対局ID：0` `記録ID：{棋譜 ID}` `開始日時` `終了日時` `棋戦` `持ち時間` `場所` `記録係` `先手` `後手` の
  ヘッダと消費時間、終局の行まである
- 一覧の対局の欄: `game_id` `game_name`（[回, 棋戦, 回戦]）`game_date` `game_disp_status`
  `game_live_status`（「終局」「不戦」）`game_player_a` / `game_player_b`（[姓, 名, 段位, ○●]）
  `game_kifu_status` `game_kifu` `game_kifu_info` `game_video`（YouTube の ID）`game_kiji` `game_venue`。
  kicho が使うのは `game_disp_status` `game_kifu_status` `game_kifu` だけ（対局者などは `.kif` から取る）
- ページの JS には `/shougi/assets/json/eventsearch/a19_honsen.json` の読み込みもある（トーナメント表。使っていない）

## 未確認

- 対局中に `/shougi/assets/kifu/{ID}.kif` が置かれるか（ページは kif.mken.io から取っている）
- 対局中の `game_kifu` に入る値の形（kif.mken.io の `playid`）。**おそらく終局後の棋譜 ID と同じ**:
  棋譜 ID は MongoDB の ObjectID の形で、先頭 8 桁が作成日時。2 月 11 日の 3 局はどれも
  2026-01-29 04:23、本戦（1 月 17 日）の `694ca723…` は 2025-12-25 に作られていて、
  **対局の前にまとめて登録した ID を中継中も終局後も使っている**と読める。同じなら、対局中に
  追っていた ID が終局後の「更新」でそのまま朝日の `.kif` に切り替わる
- ページの更新は KIF をまるごと取り直して盤を描き直すだけ（自動更新 30 秒・60 秒、手動更新）。
  差分の仕組みは無いので、取りに行く先さえあれば kicho の「更新」（`Refresh`）の形に乗る
- 朝日杯以外の中継（同じ部品を使うページがあるか）

## 動作確認に使える棋譜（第19回 2月11日）

| 局 | 棋譜 ID |
|---|---|
| 準決勝 佐藤天彦九段 − 藤井聡太名人・竜王 | `697ae0c278f23b5282104e60` |
| 準決勝 伊藤匠二冠 − 阿部健治郎七段 | `697ae0c378f23b5282104e62` |
| 決勝 伊藤匠二冠 − 藤井聡太名人・竜王（中継ページの URL ではこれになる） | `697ae0c59a8e5b0ee9e2bb95` |
