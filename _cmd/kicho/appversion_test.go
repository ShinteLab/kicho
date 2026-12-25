package main

import (
	"testing"

	"github.com/ShinteLab/kicho"
)

// 埋め込まれた版と印を名乗り、何も埋め込まれていなければ ライブラリの版のままなこと。
func TestDisplayVersion(t *testing.T) {
	v, l := buildVersion, buildLabel
	t.Cleanup(func() { buildVersion, buildLabel = v, l })

	cases := []struct {
		version, label string
		want           string
	}{
		{"", "", kicho.Version()}, // 配るビルド
		{"0.2.4", "DEV", "0.2.4+DEV"},
		{"0.2.4", "Local", "0.2.4+Local"},
	}
	for _, c := range cases {
		buildVersion, buildLabel = c.version, c.label
		if got := displayVersion(); got != c.want {
			t.Errorf("version=%q label=%q: %q, want %q", c.version, c.label, got, c.want)
		}
	}
}
