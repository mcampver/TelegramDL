package jly

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

const botTestID = 7777

type fakeTransport struct {
	mu        sync.Mutex
	history   []*tg.Message
	sent      []string
	clickErr  error
	nextID    int
	resolveOK bool
}

func (f *fakeTransport) ResolveBot(context.Context) (int64, error) {
	if !f.resolveOK {
		return 0, errors.New("not connected")
	}
	return botTestID, nil
}

func (f *fakeTransport) Send(_ context.Context, botID int64, text string) (*tg.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, text)
	f.nextID++
	return &tg.Message{ID: f.nextID, Out: true, Message: text, PeerID: &tg.PeerUser{UserID: botID}}, nil
}

func (f *fakeTransport) History(context.Context, int64, int) ([]*tg.Message, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.history, nil
}

func (f *fakeTransport) Callback(context.Context, int64, int, []byte) (string, error) {
	return "", f.clickErr
}

type harness struct {
	svc     *Service
	tr      *fakeTransport
	queued  []int
	now     time.Time
	pending []func()
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{tr: &fakeTransport{resolveOK: true, nextID: 1000}, now: time.Unix(1_800_000_000, 0)}
	h.svc = NewService(h.tr, func(botID int64, msg *tg.Message) (string, error) {
		if botID != botTestID {
			t.Fatalf("enqueue for wrong bot %d", botID)
		}
		h.queued = append(h.queued, msg.ID)
		return "dl-" + string(rune('a'+len(h.queued))), nil
	})
	h.svc.now = func() time.Time { return h.now }
	h.svc.after = func(_ time.Duration, f func()) { h.pending = append(h.pending, f) }
	if err := h.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	return h
}

func botFile(id int, name string) *tg.Message {
	return &tg.Message{ID: id, PeerID: &tg.PeerUser{UserID: botTestID}, Message: "Title: " + name,
		Media: &tg.MessageMediaDocument{Document: &tg.Document{Size: 10,
			Attributes: []tg.DocumentAttributeClass{&tg.DocumentAttributeFilename{FileName: name}}}}}
}

func botText(id int, text string) *tg.Message {
	return &tg.Message{ID: id, PeerID: &tg.PeerUser{UserID: botTestID}, Message: text}
}

func TestRefreshKeepsLatestListing(t *testing.T) {
	h := newHarness(t)
	old := realListingMsg()
	old.ID = 10
	newer := realListingMsg()
	newer.ID = 20
	newer.Message = "💠Plan: x\n📘Localización: /tgdowntest\n\n📂Carpeta Vacía"
	newer.Entities = nil
	h.tr.history = []*tg.Message{newer, old} // Telegram: del más nuevo al más viejo
	if err := h.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	st := h.svc.State()
	if !st.Ready || len(st.Messages) != 2 || st.Messages[0].ID != 10 {
		t.Fatalf("%+v", st)
	}
	if st.Listing == nil || st.Listing.Location != "/tgdowntest" || st.Listing.MessageID != 20 {
		t.Fatalf("listing %+v", st.Listing)
	}
}

func TestObserveIgnoresOtherChats(t *testing.T) {
	h := newHarness(t)
	rev := h.svc.Rev()
	h.svc.Observe(&tg.Message{ID: 5, PeerID: &tg.PeerUser{UserID: 1}, Message: "hola"})
	h.svc.Observe(&tg.Message{ID: 6, PeerID: &tg.PeerChannel{ChannelID: botTestID}, Message: "hola"})
	if h.svc.Rev() != rev || len(h.svc.State().Messages) != 0 {
		t.Fatal("messages from other chats must be ignored")
	}
}

// El bot edita el mismo mensaje para navegar menús y mostrar progreso.
func TestObserveEditReplacesMessage(t *testing.T) {
	h := newHarness(t)
	h.svc.Observe(botText(80628, "💠 Bot ajustes:"))
	edited := botText(80628, "💠 Bot Automatización:")
	edited.SetEditDate(99)
	h.svc.Observe(edited)
	st := h.svc.State()
	if len(st.Messages) != 1 || st.Messages[0].Text != "💠 Bot Automatización:" || st.Messages[0].Edit != 99 {
		t.Fatalf("%+v", st.Messages)
	}
}

func TestObserveDelete(t *testing.T) {
	h := newHarness(t)
	h.svc.Observe(botText(1, "a"))
	h.svc.Observe(botText(2, "b"))
	h.svc.ObserveDelete([]int{1, 999})
	st := h.svc.State()
	if len(st.Messages) != 1 || st.Messages[0].ID != 2 {
		t.Fatalf("%+v", st.Messages)
	}
}

// Flujo real de /upload: el bot manda el archivo y luego «Task has been
// Completed!». Los archivos entre medias se encolan; los de después, no.
func TestUploadAutoQueuesUntilTaskCompleted(t *testing.T) {
	h := newHarness(t)
	h.svc.Observe(botFile(50, "antes.dat")) // sin /upload pendiente
	if err := h.svc.Run(context.Background(), Op{Op: "upload", Index: ip(2)}); err != nil {
		t.Fatal(err)
	}
	if h.tr.sent[0] != "/upload 2" || !h.svc.State().Expecting {
		t.Fatalf("sent=%v expecting=%v", h.tr.sent, h.svc.State().Expecting)
	}
	h.svc.Observe(botFile(80625, "prueba.dat"))
	h.svc.Observe(botFile(80625, "prueba.dat")) // edición: no se encola dos veces
	h.svc.Observe(botText(80626, "Task has been Completed!\nprueba.dat\n┠ Total Files: 1"))
	h.svc.Observe(botFile(80627, "despues.dat"))
	if len(h.queued) != 1 || h.queued[0] != 80625 {
		t.Fatalf("queued %v", h.queued)
	}
	st := h.svc.State()
	if st.Expecting {
		t.Fatal("expectation must end with Task has been Completed")
	}
	for _, m := range st.Messages {
		if m.ID == 80625 && m.QueuedID == "" {
			t.Fatal("queued id must be shown on the message")
		}
	}
}

func TestUploadExpectationExpires(t *testing.T) {
	h := newHarness(t)
	_ = h.svc.Run(context.Background(), Op{Op: "upload", Index: ip(0)})
	h.now = h.now.Add(expectWindow + time.Second)
	h.svc.Observe(botFile(60, "tarde.dat"))
	if len(h.queued) != 0 {
		t.Fatalf("queued after window: %v", h.queued)
	}
}

// Si el update en vivo se pierde, el refresco del historial también encola.
func TestRefreshQueuesMissedUploadedFile(t *testing.T) {
	h := newHarness(t)
	_ = h.svc.Run(context.Background(), Op{Op: "upload", Index: ip(0)})
	h.tr.history = []*tg.Message{
		botText(71, "Task has been Completed!"),
		botFile(70, "perdido.dat"),
	}
	if err := h.svc.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(h.queued) != 1 || h.queued[0] != 70 {
		t.Fatalf("queued %v", h.queued)
	}
	if h.svc.State().Expecting {
		t.Fatal("expectation must end")
	}
}

func TestDownloadManual(t *testing.T) {
	h := newHarness(t)
	h.svc.Observe(botFile(80, "a.mkv"))
	h.svc.Observe(botText(81, "sin archivo"))
	if _, err := h.svc.Download(80); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Download(81); err == nil {
		t.Fatal("text message must not be downloadable")
	}
}

func TestClickIgnoresBotResponseTimeout(t *testing.T) {
	h := newHarness(t)
	h.tr.clickErr = tgerr.New(400, "BOT_RESPONSE_TIMEOUT")
	if _, err := h.svc.Click(context.Background(), 1, []byte("x")); err != nil {
		t.Fatalf("timeout must be ignored: %v", err)
	}
	if len(h.pending) == 0 {
		t.Fatal("click must schedule a refresh")
	}
	h.tr.clickErr = tgerr.New(400, "MESSAGE_ID_INVALID")
	if _, err := h.svc.Click(context.Background(), 1, []byte("x")); err == nil {
		t.Fatal("real errors must surface")
	}
}

func TestRunRejectsInvalidWithoutSending(t *testing.T) {
	h := newHarness(t)
	if err := h.svc.Run(context.Background(), Op{Op: "mkdir", Name: "a_b"}); !errors.Is(err, ErrBadFolderName) {
		t.Fatal(err)
	}
	if len(h.tr.sent) != 0 {
		t.Fatalf("sent %v", h.tr.sent)
	}
}

func TestResolveErrorIsReported(t *testing.T) {
	tr := &fakeTransport{}
	svc := NewService(tr, nil)
	if err := svc.Refresh(context.Background()); err == nil {
		t.Fatal("want error")
	}
	if st := svc.State(); st.Ready || st.Error == "" {
		t.Fatalf("%+v", st)
	}
}

func TestTrimKeepsNewest(t *testing.T) {
	h := newHarness(t)
	for i := 1; i <= maxMessages+20; i++ {
		h.svc.Observe(botText(i, "m"))
	}
	st := h.svc.State()
	if len(st.Messages) != maxMessages || st.Messages[0].ID != 21 {
		t.Fatalf("len=%d first=%d", len(st.Messages), st.Messages[0].ID)
	}
}

func TestRevNilSafe(t *testing.T) {
	var s *Service
	if s.Rev() != 0 {
		t.Fatal("nil service must report rev 0")
	}
}
