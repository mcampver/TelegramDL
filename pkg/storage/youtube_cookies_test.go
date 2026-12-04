package storage

import (
	"testing"

	"tgdown/pkg/config"
)

func TestYouTubeCookiesBrowserPersists(t *testing.T) {
	st := newTestStorage(t)
	cfg := config.DefaultConfig()
	cfg.YouTubeCookiesBrowser = "firefox"
	if err := st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := st.LoadConfig(config.DefaultConfig(), "")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.YouTubeCookiesBrowser != "firefox" {
		t.Fatalf("got %q", loaded.YouTubeCookiesBrowser)
	}

	// Volver a «sin cookies» también se guarda.
	cfg.YouTubeCookiesBrowser = ""
	if err := st.SaveConfig(cfg); err != nil {
		t.Fatal(err)
	}
	loaded, _ = st.LoadConfig(config.DefaultConfig(), "")
	if loaded.YouTubeCookiesBrowser != "" {
		t.Fatalf("got %q after clearing", loaded.YouTubeCookiesBrowser)
	}
}
