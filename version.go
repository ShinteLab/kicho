package kicho

import (
	_ "embed"
	"strings"
)

// version は kicho の版。⚠️ 手で書き換えないこと。リリース（go run ./_cmd/build.go deploy）が
// このファイルを書き換えてコミットし、そのコミットに v+版 のタグを打つ。
//
//go:embed _cmd/version
var version string

// Version は kicho の版（"0.9.1" など。先頭に v は付けない）を返す。
// リリースとリリースの間のコミットでは、直前にリリースした版のまま。
func Version() string { return strings.TrimSpace(version) }
