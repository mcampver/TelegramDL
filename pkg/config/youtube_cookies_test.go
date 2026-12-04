package config

import "testing"

func TestNormalizeYouTubeCookiesBrowser(t *testing.T) {
	cases := map[string]string{
		"":                    "",
		"firefox":             "firefox",
		" Firefox ":           "firefox",
		"EDGE":                "edge",
		"lynx":                "",
		"firefox --exec calc": "",
	}
	for in, want := range cases {
		cfg := DefaultConfig()
		cfg.YouTubeCookiesBrowser = in
		if got := NormalizeConfig(cfg).YouTubeCookiesBrowser; got != want {
			t.Errorf("NormalizeConfig(%q) = %q, want %q", in, got, want)
		}
	}
}
