package main

import (
	_ "embed"
	"strings"
)

// version はアプリの版の唯一の正。⚠️ 手で書き換えないこと（`go run ./_cmd/build.go versionup` が
// config.yml や package.json へも写す）。ログに出すのは displayVersion()。
//
//go:embed version
var version string

// _cmd/build.go ldflags が -ldflags -X で埋め込む（build/<OS>/Taskfile.yml の BUILD_INFO）。
// 配るビルド（build.go deploy）では buildVersion と buildLabel は空。
var (
	buildVersion string // 次の版。空なら version の版
	buildLabel   string // 版の後ろに + で付ける印（DEV / Local）
	buildCommit  string // ビルドしたコミット（wails3 dev では空）
)

// displayVersion は人に見せる版。配るビルドは version のまま、
// wails3 dev は「次の版+DEV」、build.go install は「次の版+Local」。
func displayVersion() string {
	v := strings.TrimSpace(version)
	if buildVersion != "" {
		v = buildVersion
	}
	if buildLabel != "" {
		v += "+" + buildLabel
	}
	return v
}
