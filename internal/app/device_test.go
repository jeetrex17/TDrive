package app

import "testing"

func TestValidateExternalURL(t *testing.T) {
	tests := map[string]bool{
		"https://t.me/c/1/2":         true,
		"HTTP://example.com":         true,
		"mailto:someone@example.com": true,
		"":                           false,
		"https:///path":              false,
		"mailto:":                    false,
		"javascript:alert(1)":        false,
		"file:///etc/passwd":         false,
		"intent://x#Intent;end":      false,
		"https://exa\nmple.com":      false,
	}
	for link, want := range tests {
		if got := validateExternalURL(link) == nil; got != want {
			t.Errorf("validateExternalURL(%q) allowed = %v, want %v", link, got, want)
		}
	}
}
