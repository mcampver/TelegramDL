package youtube

import (
	"errors"
	"testing"
)

func TestParseVideoURL(t *testing.T) {
	ok := map[string]string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ":              "dQw4w9WgXcQ",
		"https://youtube.com/watch?v=dQw4w9WgXcQ&t=42s&list=PL123": "dQw4w9WgXcQ",
		"youtube.com/watch?v=dQw4w9WgXcQ":                          "dQw4w9WgXcQ",
		"  https://youtu.be/dQw4w9WgXcQ?si=abc  ":                  "dQw4w9WgXcQ",
		"https://m.youtube.com/watch?v=dQw4w9WgXcQ":                "dQw4w9WgXcQ",
		"https://music.youtube.com/watch?v=dQw4w9WgXcQ":            "dQw4w9WgXcQ",
		"https://www.youtube.com/shorts/dQw4w9WgXcQ":               "dQw4w9WgXcQ",
		"https://www.youtube.com/live/dQw4w9WgXcQ?feature=share":   "dQw4w9WgXcQ",
		"https://www.youtube.com/embed/dQw4w9WgXcQ":                "dQw4w9WgXcQ",
		"https://www.youtube-nocookie.com/embed/dQw4w9WgXcQ":       "dQw4w9WgXcQ",
		"http://WWW.YOUTUBE.COM/watch?v=a-b_c1234XY":               "a-b_c1234XY",
	}
	for in, want := range ok {
		got, err := ParseVideoURL(in)
		if err != nil || got != want {
			t.Errorf("ParseVideoURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"",
		"https://vimeo.com/123456",
		"https://youtube.com.evil.com/watch?v=dQw4w9WgXcQ",
		"https://www.youtube.com/watch?v=short",
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ--exec",
		"https://www.youtube.com/playlist?list=PL123",
		"https://www.youtube.com/@canal",
		"file:///etc/passwd",
		"--exec calc.exe",
		"ftp://youtube.com/watch?v=dQw4w9WgXcQ",
	}
	for _, in := range bad {
		if id, err := ParseVideoURL(in); !errors.Is(err, ErrInvalidURL) {
			t.Errorf("ParseVideoURL(%q) = %q, %v; want ErrInvalidURL", in, id, err)
		}
	}
}

func TestCanonicalURL(t *testing.T) {
	if got := CanonicalURL("dQw4w9WgXcQ"); got != "https://www.youtube.com/watch?v=dQw4w9WgXcQ" {
		t.Fatal(got)
	}
}
