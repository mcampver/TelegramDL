package youtube

import (
	"errors"
	"os"
	"testing"
)

func loadSample(t *testing.T) VideoInfo {
	t.Helper()
	data, err := os.ReadFile("testdata/info_sample.json")
	if err != nil {
		t.Fatal(err)
	}
	info, err := ParseInfo(data)
	if err != nil {
		t.Fatalf("ParseInfo: %v", err)
	}
	return info
}

func TestParseInfoMetadata(t *testing.T) {
	info := loadSample(t)
	if info.ID != "aBcDeFgHiJk" || info.Title != "Concierto completo 4K" || info.Uploader != "Canal de prueba" || info.Duration != 3600 {
		t.Fatalf("metadata: %+v", info)
	}
}

func TestBuildOptionsPairsCompatibleAudioAndSorts(t *testing.T) {
	info := loadSample(t)
	want := []struct {
		formatID  string
		container string
		height    int
		fps       int
		hdr       bool
		size      int64
		approx    bool
		merge     bool
	}{
		// 2160p: HDR primero, luego mp4 y webm.
		{"337+251", "webm", 2160, 25, true, 13500000000 + 60840000, false, true},
		{"401+140", "mp4", 2160, 25, false, 8100000000 + 58275000, false, true},
		{"313+251", "webm", 2160, 25, false, 7200000000 + 60840000, true, true},
		{"299+140", "mp4", 1080, 50, false, 2700000000 + 58275000, false, true},
		{"137+140", "mp4", 1080, 25, false, 1800000000 + 58275000, false, true},
		// 248 no trae tamaño: se estima con el bitrate (2600 kbps * 3600 s).
		{"248+251", "webm", 1080, 25, false, 2600*1000/8*3600 + 60840000, true, true},
		// El 136 por HTTPS gana al HLS de la misma calidad aunque tenga algo menos de bitrate.
		{"136+140", "mp4", 720, 25, false, 675000000 + 58275000, false, true},
		{"134+140", "mp4", 360, 25, false, 144000000 + 58275000, false, true},
		// El combinado "18" se ofrece aunque haya 134+140: es lo único que baja sin ffmpeg.
		{"18", "mp4", 360, 25, false, 225450000, true, false},
		{"243+251", "webm", 360, 25, false, 126000000 + 60840000, false, true},
		{"140", "m4a", 0, 0, false, 58275000, false, false},
		{"251", "webm", 0, 0, false, 60840000, false, false},
	}
	if len(info.Options) != len(want) {
		for _, o := range info.Options {
			t.Logf("%+v", o)
		}
		t.Fatalf("got %d options, want %d", len(info.Options), len(want))
	}
	for i, w := range want {
		o := info.Options[i]
		if o.FormatID != w.formatID || o.Container != w.container || o.Height != w.height || o.FPS != w.fps ||
			o.HDR != w.hdr || o.Size != w.size || o.SizeApprox != w.approx || o.NeedsMerge != w.merge {
			t.Errorf("option %d = %+v, want %+v", i, o, w)
		}
	}
	if last := info.Options[len(info.Options)-1]; !last.AudioOnly {
		t.Errorf("audio-only options must go last: %+v", last)
	}
}

func TestBuildOptionsSkipsHLSMuxedWhenSeparateExists(t *testing.T) {
	info := loadSample(t)
	if _, ok := info.FindOption("93"); ok {
		t.Fatal("HLS muxed 360p should be hidden: 134+140 covers it")
	}
	// Sin opción separada de esa calidad, el HLS combinado sí aparece.
	opts := BuildOptions([]rawFormat{
		{FormatID: "95", Ext: "mp4", VCodec: "avc1", ACodec: "mp4a", Height: 720, FPS: 30, TBR: 2500, Protocol: "m3u8_native"},
	}, 60)
	if len(opts) != 1 || opts[0].FormatID != "95" || opts[0].NeedsMerge {
		t.Fatalf("got %+v", opts)
	}
}

func TestBuildOptionsFallsBackToMKVWithoutCompatibleAudio(t *testing.T) {
	opts := BuildOptions([]rawFormat{
		{FormatID: "137", Ext: "mp4", VCodec: "avc1", ACodec: "none", Height: 1080, FPS: 30, Filesize: 1000},
		{FormatID: "251", Ext: "webm", VCodec: "none", ACodec: "opus", ABR: 130, Filesize: 100},
	}, 60)
	if opts[0].FormatID != "137+251" || opts[0].Container != "mkv" || opts[0].Size != 1100 {
		t.Fatalf("mp4 video with only opus audio must merge into mkv: %+v", opts[0])
	}
}

func TestParseInfoErrors(t *testing.T) {
	cases := []struct {
		name string
		json string
		want error
	}{
		{"live", `{"id":"x","is_live":true,"formats":[]}`, ErrLive},
		{"upcoming", `{"id":"x","live_status":"is_upcoming"}`, ErrLive},
		{"playlist", `{"_type":"playlist","entries":[]}`, ErrInvalidURL},
		{"no formats", `{"id":"x","duration":10,"formats":[{"format_id":"sb0","ext":"mhtml","vcodec":"none","acodec":"none"}]}`, ErrNoFormats},
	}
	for _, c := range cases {
		if _, err := ParseInfo([]byte(c.json)); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", c.name, err, c.want)
		}
	}
	if _, err := ParseInfo([]byte("not json")); err == nil {
		t.Error("garbage must fail")
	}
}

func TestShortCodec(t *testing.T) {
	for in, want := range map[string]string{"avc1.640028": "avc1", "mp4a.40.2": "mp4a", "opus": "opus", "": ""} {
		if got := shortCodec(in); got != want {
			t.Errorf("shortCodec(%q) = %q", in, got)
		}
	}
}
