package app

import "testing"

func TestParseTelegramPostURL(t *testing.T) {
	for raw, want := range map[string]struct {
		channel string
		post    int64
	}{
		"https://t.me/durov/123":                 {"durov", 123},
		"https://t.me/s/durov/123":               {"durov", 123},
		"https://www.t.me/telegram/9?single":     {"telegram", 9},
		"http://telegram.me/somechannel/42":      {"somechannel", 42},
		"  https://T.ME/durov/7/  ":              {"durov", 7},
		"https://t.me/durov/7#comments":          {"durov", 7},
		"https://www.telegram.me/s/Channel_1/10": {"Channel_1", 10},
		"https://t.me/durov/2147483647":          {"durov", 2147483647},
	} {
		channel, post, ok := parseTelegramPostURL(raw)
		if !ok || channel != want.channel || post != want.post {
			t.Errorf("parseTelegramPostURL(%q) = %q, %d, %v; want %q, %d", raw, channel, post, ok, want.channel, want.post)
		}
	}
	for _, raw := range []string{
		"https://t.me/durov",
		"https://t.me/c/1234567/89",
		"https://t.me/+AbCdEf/1",
		"https://t.me/joinchat/AbCdEf",
		"https://t.me/durov/0",
		"https://t.me/durov/007",
		"https://t.me/durov/-1",
		"https://t.me/durov/99999999999",
		"https://t.me/durov/12/34",
		"https://t.me:8443/durov/1",
		"https://user@t.me/durov/1",
		"https://t.me.evil.example/durov/1",
		"ftp://t.me/durov/1",
		"https://example.com/durov/1",
		// Telegram message IDs are 32-bit signed integers.
		"https://t.me/durov/2147483648",
	} {
		if channel, post, ok := parseTelegramPostURL(raw); ok {
			t.Errorf("parseTelegramPostURL(%q) accepted %q/%d", raw, channel, post)
		}
	}
}

func TestTelegramPostImportRefusesEncryptionBeforeAnyWork(t *testing.T) {
	a := &App{}
	result := a.importTelegramPost(URLImportRequest{URL: "https://t.me/durov/1", Encrypt: true, ExpectedChannelID: 5, BatchID: "b"})
	if result.Result.OK || len(result.Failures) != 1 {
		t.Fatalf("encrypted Telegram post import = %+v, want a single refusal", result)
	}
}
