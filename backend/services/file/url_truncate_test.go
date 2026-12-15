package file

import (
	"testing"
	"unicode/utf8"
)

func TestTruncateUTF8KeepsTextAfterInvalidBytes(t *testing.T) {
	if got := truncateUTF8("ab\xffcdefgh", 6); got != "abcdef" {
		t.Fatalf("truncateUTF8 = %q, want %q", got, "abcdef")
	}
	if short := truncateUTF8("ok\xfe", 10); short != "ok" || !utf8.ValidString(short) {
		t.Fatalf("short invalid text = %q, want %q", short, "ok")
	}
	if cut := truncateUTF8("h\u00e9llo", 2); cut != "h" {
		t.Fatalf("cut inside a character = %q, want %q", cut, "h")
	}
}
