package jly

import (
	"testing"

	"github.com/gotd/td/tg"
)

// Respuesta real de /ls capturada el 2026-12-08 (mensaje 80609), con los
// offsets UTF-16 exactos que mandó Telegram.
const realListing = "💠Plan: premium 40.0GiB Storage\n\n⏳Tiempo: 31s / 72 h\n🔐 CODE: 6898 (directorio)\n📔Tu directorio actual ⬇️\n📘Localización: /\n\n0 📂 tgdown test dos\n1 📂 tgdowntest\n2 📄 1Mb.dat | 1.0MiB \n\n📋Enlace del directorio\n/ls Ver archivos\n/back Subir un nivel\n/deleteall Eliminar directorio raíz"

const (
	urlDir1 = "https://jlyservices.duckdns.org/780751770/tgdown%20test%20dos/?code=6898"
	urlDir2 = "https://jlyservices.duckdns.org/780751770/tgdowntest/?code=6898"
	urlFile = "https://jlyservices.duckdns.org/download/780751770/1Mb.dat?code=6898"
	urlRoot = "https://jlyservices.duckdns.org/780751770/?code=6898"
)

func realListingMsg() *tg.Message {
	return &tg.Message{
		ID:      80609,
		Message: realListing,
		PeerID:  &tg.PeerUser{UserID: botTestID},
		Entities: []tg.MessageEntityClass{
			&tg.MessageEntityTextURL{Offset: 130, Length: 15, URL: urlDir1},
			&tg.MessageEntityTextURL{Offset: 151, Length: 10, URL: urlDir2},
			&tg.MessageEntityTextURL{Offset: 167, Length: 7, URL: urlFile},
			&tg.MessageEntityTextURL{Offset: 188, Length: 21, URL: urlRoot},
		},
	}
}

// Sin la conversión a UTF-16 los offsets caen en mitad de un emoji y los
// enlaces apuntan a texto equivocado.
func TestBuildSegmentsUsesUTF16Offsets(t *testing.T) {
	m := convert(realListingMsg())
	got := map[string]string{}
	for _, s := range m.Segments {
		if s.URL != "" {
			got[s.Text] = s.URL
		}
	}
	want := map[string]string{
		"tgdown test dos":       urlDir1,
		"tgdowntest":            urlDir2,
		"1Mb.dat":               urlFile,
		"Enlace del directorio": urlRoot,
	}
	for text, url := range want {
		if got[text] != url {
			t.Errorf("segment %q: url=%q, want %q (all: %v)", text, got[text], url, got)
		}
	}
	var joined string
	for _, s := range m.Segments {
		joined += s.Text
	}
	if joined != realListing {
		t.Fatalf("segments must rebuild the original text")
	}
}

func TestParseRealListing(t *testing.T) {
	m := convert(realListingMsg())
	if m.Kind != KindListing || m.Listing == nil {
		t.Fatalf("kind=%s listing=%v", m.Kind, m.Listing)
	}
	l := m.Listing
	if l.Plan != "premium 40.0GiB Storage" || l.Time != "31s / 72 h" || l.Code != "6898" || l.Location != "/" {
		t.Fatalf("header: %+v", l)
	}
	if l.DirURL != urlRoot {
		t.Fatalf("dir url %q", l.DirURL)
	}
	want := []Entry{
		{Index: 0, Name: "tgdown test dos", IsDir: true, URL: urlDir1},
		{Index: 1, Name: "tgdowntest", IsDir: true, URL: urlDir2},
		{Index: 2, Name: "1Mb.dat", Size: "1.0MiB", URL: urlFile},
	}
	if len(l.Entries) != len(want) {
		t.Fatalf("entries: %+v", l.Entries)
	}
	for i, e := range want {
		if l.Entries[i] != e {
			t.Errorf("entry %d = %+v, want %+v", i, l.Entries[i], e)
		}
	}
	if l.MessageID != 80609 {
		t.Fatalf("message id %d", l.MessageID)
	}
}

func TestParseEmptySubfolderListing(t *testing.T) {
	text := "💠Plan: premium 40.0GiB Storage\n\n⏳Tiempo: 4m:31s / 72 h\n🔐 CODE: 6898 (directorio)\n📔Tu directorio actual ⬇️\n📘Localización: /tgdown test dos\n\n📂Carpeta Vacía\n\n📋Enlace del directorio\n/ls Ver archivos\n/back Subir un nivel"
	l := parseListing(text, nil)
	if l == nil || l.Location != "/tgdown test dos" || len(l.Entries) != 0 || l.Time != "4m:31s / 72 h" {
		t.Fatalf("%+v", l)
	}
}

func TestClassifyRealMessages(t *testing.T) {
	cases := []struct {
		text string
		kind string
		pct  float64
	}{
		{"❌#mkdir #error El nombre solo puede contener letras, números y espacios, sin símbolos.", KindError, 0},
		{"📦#seven #done\n\n🗂Archivo: /prueba.dat", KindDone, 0},
		{"📦#DirectLink #ok\n\nURL . 1 / 1\nF.Name.: 1Mb.dat\nsize.: 1.00MB\n\n/1Mb.dat\nOK", KindDone, 0},
		{"Task has been Completed!\nprueba.dat\n┠ Total Files: 1", KindDone, 0},
		{"None\n[□□□□□□□□□□□□] 0%\n┠ Processed: 0 of 1.00MB\n┠ Status: #Compression #Cola", KindProgress, 0},
		{"x\n[■■■■■■□□□□□□] 52.4%\n┠ Speed: 1MB/s", KindProgress, 52.4},
		{"✔️Ha cambiado de ubicación\n\n/tgdowntest\n\n...", KindText, 0},
	}
	for _, c := range cases {
		kind, pct := classify(c.text, nil)
		if kind != c.kind || pct != c.pct {
			t.Errorf("%q: got %s %.1f, want %s %.1f", c.text[:20], kind, pct, c.kind, c.pct)
		}
	}
}

func TestFileOfSkipsStickers(t *testing.T) {
	sticker := &tg.Message{Media: &tg.MessageMediaDocument{Document: &tg.Document{
		MimeType:   "application/x-tgsticker",
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "AnimatedSticker.tgs"}},
	}}}
	if f := fileOf(sticker); f != nil {
		t.Fatalf("sticker counted as file: %+v", f)
	}
	doc := &tg.Message{Media: &tg.MessageMediaDocument{Document: &tg.Document{
		Size:       1048576,
		Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: "prueba.dat"}},
	}}}
	if f := fileOf(doc); f == nil || f.Name != "prueba.dat" || f.Size != 1048576 {
		t.Fatalf("doc: %+v", f)
	}
}

func TestConvertInlineButtons(t *testing.T) {
	msg := &tg.Message{ID: 80633, Message: "¿Dónde quieres recibir la descarga Torrent?",
		ReplyMarkup: &tg.ReplyInlineMarkup{Rows: []tg.KeyboardButtonRow{
			{Buttons: []tg.KeyboardButtonClass{
				&tg.KeyboardButtonCallback{Text: "Telegram", Data: []byte("jlyt:b07e:tg")},
				&tg.KeyboardButtonCallback{Text: "File to Link", Data: []byte("jlyt:b07e:link")},
			}},
			{Buttons: []tg.KeyboardButtonClass{&tg.KeyboardButtonURL{Text: "Guía", URL: "https://telegra.ph/x"}}},
		}}}
	m := convert(msg)
	if len(m.Buttons) != 2 || len(m.Buttons[0]) != 2 || string(m.Buttons[0][1].Data) != "jlyt:b07e:link" || m.Buttons[1][0].URL != "https://telegra.ph/x" {
		t.Fatalf("%+v", m.Buttons)
	}
}
