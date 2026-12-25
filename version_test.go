package kicho

import (
	"regexp"
	"testing"
)

// 版は X.Y.Z だけで、改行や先頭の v が混ざらないこと（使う側がそのまま表示・比較できる）。
func TestVersion(t *testing.T) {
	if v := Version(); !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(v) {
		t.Errorf("Version() = %q, want X.Y.Z", v)
	}
}
