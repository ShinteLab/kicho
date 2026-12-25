package main

import "github.com/ShinteLab/kicho"

// このアプリは自分の版を持たず、ライブラリの版（kicho.Version）を名乗る。
//
// _cmd/build.go ldflags が -ldflags -X で埋め込む（build/<OS>/Taskfile.yml の BUILD_INFO）。
// 配るビルド（build.go deploy）では buildVersion と buildLabel は空。
var (
	buildVersion string // 次の版。空なら kicho.Version()
	buildLabel   string // 版の後ろに + で付ける印（DEV / Local）
	buildCommit  string // ビルドしたコミット（wails3 dev では空）
)

// displayVersion は人に見せる版。配るビルドは kicho.Version() のまま、
// wails3 dev は「次の版+DEV」、build.go install は「次の版+Local」。
func displayVersion() string {
	v := kicho.Version()
	if buildVersion != "" {
		v = buildVersion
	}
	if buildLabel != "" {
		v += "+" + buildLabel
	}
	return v
}
