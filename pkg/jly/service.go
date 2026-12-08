package jly

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"
)

// BotUsername es el bot con el que habla la integración.
const BotUsername = "JLySearch_bot"

const (
	// maxMessages acota cuántos mensajes del chat se guardan en memoria.
	maxMessages = 200
	// historyLimit es cuántos mensajes se piden al abrir o refrescar.
	historyLimit = 40
	// expectWindow es cuánto se espera, tras pedir /upload desde el panel, a
	// que el bot mande los archivos para encolarlos solos.
	expectWindow = 30 * time.Minute
	// refreshDelay es la espera antes de releer el historial tras enviar algo.
	// Cubre el caso de que los updates en vivo no lleguen.
	refreshDelay = 2500 * time.Millisecond
)

// Transport es lo que el servicio necesita de Telegram. La implementación real
// está en transport.go; los tests usan una falsa.
type Transport interface {
	ResolveBot(ctx context.Context) (int64, error)
	Send(ctx context.Context, botID int64, text string) (*tg.Message, error)
	History(ctx context.Context, botID int64, limit int) ([]*tg.Message, error)
	Callback(ctx context.Context, botID int64, msgID int, data []byte) (string, error)
}

// Enqueuer pone en la cola de descargas el archivo del mensaje msg del chat
// botID. Devuelve el ID de la descarga.
type Enqueuer func(botID int64, msg *tg.Message) (string, error)

// Button es un botón inline del bot.
type Button struct {
	Text string `json:"text"`
	Data []byte `json:"data,omitempty"` // callback; JSON lo manda en base64
	URL  string `json:"url,omitempty"`
}

// File describe el adjunto de un mensaje.
type File struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// Message es un mensaje del chat con el bot, ya preparado para el panel.
type Message struct {
	ID       int        `json:"id"`
	Out      bool       `json:"out"`
	Date     int        `json:"date"`
	Edit     int        `json:"edit,omitempty"`
	Text     string     `json:"text"`
	Segments []Segment  `json:"segments"`
	Buttons  [][]Button `json:"buttons,omitempty"`
	File     *File      `json:"file,omitempty"`
	Listing  *Listing   `json:"listing,omitempty"`
	Kind     string     `json:"kind"`
	Progress float64    `json:"progress,omitempty"`
	QueuedID string     `json:"queued_id,omitempty"`
}

// State es lo que devuelve /api/jly/state.
type State struct {
	Ready     bool      `json:"ready"`
	Error     string    `json:"error,omitempty"`
	Rev       uint64    `json:"rev"`
	Messages  []Message `json:"messages"`
	Listing   *Listing  `json:"listing,omitempty"`
	Expecting bool      `json:"expecting"`
}

// Service mantiene el chat con el bot y ejecuta lo que pide el panel.
type Service struct {
	tr      Transport
	enqueue Enqueuer
	now     func() time.Time
	after   func(time.Duration, func())

	mu          sync.Mutex
	botID       int64
	msgs        map[int]*Message
	raw         map[int]*tg.Message
	rev         uint64
	lastErr     string
	expectUntil time.Time
	onChange    func()
}

// NewService crea el servicio. enqueue puede ser nil (sin descarga a disco).
func NewService(tr Transport, enqueue Enqueuer) *Service {
	return &Service{
		tr:      tr,
		enqueue: enqueue,
		now:     time.Now,
		after:   func(d time.Duration, f func()) { time.AfterFunc(d, f) },
		msgs:    make(map[int]*Message),
		raw:     make(map[int]*tg.Message),
	}
}

// OnChange registra un aviso para cada cambio de estado (el servidor lo usa
// para empujar la revisión por WebSocket).
func (s *Service) OnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// Rev es la revisión actual: cambia con cada mensaje nuevo, editado o borrado.
// Admite receptor nil (servidores de test sin integración) y devuelve 0.
func (s *Service) Rev() uint64 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.rev
}

// bumpLocked sube la revisión y devuelve el aviso a llamar fuera del candado.
func (s *Service) bumpLocked() func() {
	s.rev++
	return s.onChange
}

func notify(fn func()) {
	if fn != nil {
		fn()
	}
}

// ensureBot resuelve el bot la primera vez.
func (s *Service) ensureBot(ctx context.Context) (int64, error) {
	s.mu.Lock()
	id := s.botID
	s.mu.Unlock()
	if id != 0 {
		return id, nil
	}
	id, err := s.tr.ResolveBot(ctx)
	if err != nil {
		return 0, err
	}
	s.mu.Lock()
	s.botID = id
	s.mu.Unlock()
	return id, nil
}

// Refresh relee el historial reciente y lo fusiona con lo que ya hay.
func (s *Service) Refresh(ctx context.Context) error {
	botID, err := s.ensureBot(ctx)
	if err != nil {
		s.setErr(err)
		return err
	}
	msgs, err := s.tr.History(ctx, botID, historyLimit)
	if err != nil {
		s.setErr(err)
		return err
	}
	// El historial llega del más nuevo al más viejo: se recorre al revés para
	// que «Task has been Completed» cierre la espera después de los archivos.
	var toQueue []int
	s.mu.Lock()
	s.lastErr = ""
	for i := len(msgs) - 1; i >= 0; i-- {
		if s.upsertLocked(msgs[i]) {
			toQueue = append(toQueue, msgs[i].ID)
		}
	}
	s.trimLocked()
	cb := s.bumpLocked()
	s.mu.Unlock()
	for _, id := range toQueue {
		_, _ = s.Download(id)
	}
	notify(cb)
	return nil
}

func (s *Service) setErr(err error) {
	s.mu.Lock()
	s.lastErr = err.Error()
	cb := s.bumpLocked()
	s.mu.Unlock()
	notify(cb)
}

// Send manda texto libre al bot (comandos, enlaces, magnets...).
func (s *Service) Send(ctx context.Context, text string) error {
	botID, err := s.ensureBot(ctx)
	if err != nil {
		return err
	}
	sent, err := s.tr.Send(ctx, botID, text)
	if err != nil {
		return err
	}
	if sent != nil {
		s.mu.Lock()
		s.upsertLocked(sent)
		cb := s.bumpLocked()
		s.mu.Unlock()
		notify(cb)
	}
	s.scheduleRefresh()
	return nil
}

// Run ejecuta una operación de la Pyroshell.
func (s *Service) Run(ctx context.Context, op Op) error {
	cmd, err := op.Build()
	if err != nil {
		return err
	}
	if op.Op == "upload" {
		s.mu.Lock()
		s.expectUntil = s.now().Add(expectWindow)
		s.mu.Unlock()
	}
	return s.Send(ctx, cmd)
}

// Click pulsa un botón inline. El bot suele tardar en contestar al callback
// aunque haga el trabajo (BOT_RESPONSE_TIMEOUT): eso no es un error para el
// usuario, así que se ignora y se relee el chat igualmente.
func (s *Service) Click(ctx context.Context, msgID int, data []byte) (string, error) {
	botID, err := s.ensureBot(ctx)
	if err != nil {
		return "", err
	}
	answer, err := s.tr.Callback(ctx, botID, msgID, data)
	if err != nil && !tgerr.Is(err, "BOT_RESPONSE_TIMEOUT") {
		return "", err
	}
	s.scheduleRefresh()
	return answer, nil
}

// Download encola el archivo de un mensaje del bot.
func (s *Service) Download(msgID int) (string, error) {
	s.mu.Lock()
	raw, ok := s.raw[msgID]
	botID := s.botID
	s.mu.Unlock()
	if !ok || raw.Media == nil {
		return "", errors.New("jly: message has no file")
	}
	if s.enqueue == nil {
		return "", errors.New("jly: downloads not available")
	}
	id, err := s.enqueue(botID, raw)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	if m, ok := s.msgs[msgID]; ok {
		m.QueuedID = id
	}
	cb := s.bumpLocked()
	s.mu.Unlock()
	notify(cb)
	return id, nil
}

func (s *Service) scheduleRefresh() {
	s.after(refreshDelay, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_ = s.Refresh(ctx)
	})
}

// Observe recibe cada mensaje que llega por updates. Solo se queda con los del
// chat con el bot.
func (s *Service) Observe(msg *tg.Message) {
	if msg == nil {
		return
	}
	peer, ok := msg.PeerID.(*tg.PeerUser)
	if !ok {
		return
	}
	s.mu.Lock()
	if s.botID == 0 || peer.UserID != s.botID {
		s.mu.Unlock()
		return
	}
	queue := s.upsertLocked(msg)
	s.trimLocked()
	cb := s.bumpLocked()
	s.mu.Unlock()
	if queue {
		_, _ = s.Download(msg.ID)
	}
	notify(cb)
}

// ObserveDelete quita del chat los mensajes borrados (el bot borra, por
// ejemplo, el menú «¿dónde quieres subirlo?» tras elegir).
func (s *Service) ObserveDelete(ids []int) {
	s.mu.Lock()
	changed := false
	for _, id := range ids {
		if _, ok := s.msgs[id]; ok {
			delete(s.msgs, id)
			delete(s.raw, id)
			changed = true
		}
	}
	var cb func()
	if changed {
		cb = s.bumpLocked()
	}
	s.mu.Unlock()
	notify(cb)
}

// upsertLocked guarda o actualiza un mensaje. Devuelve true si es un archivo
// nuevo del bot que hay que encolar porque el panel pidió un /upload.
func (s *Service) upsertLocked(msg *tg.Message) bool {
	prev, existed := s.msgs[msg.ID]
	m := convert(msg)
	if existed {
		m.QueuedID = prev.QueuedID
	}
	s.msgs[msg.ID] = m
	s.raw[msg.ID] = msg

	if msg.Out {
		return false
	}
	expecting := s.now().Before(s.expectUntil)
	if isTaskCompleted(m.Text) && !existed {
		s.expectUntil = time.Time{}
	}
	return !existed && expecting && m.File != nil && m.QueuedID == ""
}

func (s *Service) trimLocked() {
	if len(s.msgs) <= maxMessages {
		return
	}
	ids := s.sortedIDsLocked()
	for _, id := range ids[:len(ids)-maxMessages] {
		delete(s.msgs, id)
		delete(s.raw, id)
	}
}

func (s *Service) sortedIDsLocked() []int {
	ids := make([]int, 0, len(s.msgs))
	for id := range s.msgs {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	return ids
}

// State devuelve una copia del estado para el panel.
func (s *Service) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := State{
		Ready:     s.botID != 0,
		Error:     s.lastErr,
		Rev:       s.rev,
		Messages:  make([]Message, 0, len(s.msgs)),
		Expecting: s.now().Before(s.expectUntil),
	}
	for _, id := range s.sortedIDsLocked() {
		m := *s.msgs[id]
		st.Messages = append(st.Messages, m)
		if m.Listing != nil {
			st.Listing = m.Listing
		}
	}
	return st
}

// convert traduce un mensaje de Telegram al formato del panel.
func convert(msg *tg.Message) *Message {
	ents := entitiesOf(msg)
	m := &Message{
		ID:       msg.ID,
		Out:      msg.Out,
		Date:     msg.Date,
		Text:     msg.Message,
		Segments: buildSegments(msg.Message, ents),
	}
	if e, ok := msg.GetEditDate(); ok {
		m.Edit = e
	}
	if !msg.Out {
		m.Listing = parseListing(msg.Message, ents)
		if m.Listing != nil {
			m.Listing.MessageID = msg.ID
		}
	}
	m.Kind, m.Progress = classify(msg.Message, m.Listing)
	m.File = fileOf(msg)
	if rm, ok := msg.ReplyMarkup.(*tg.ReplyInlineMarkup); ok {
		for _, row := range rm.Rows {
			var r []Button
			for _, b := range row.Buttons {
				switch v := b.(type) {
				case *tg.KeyboardButtonCallback:
					r = append(r, Button{Text: v.Text, Data: v.Data})
				case *tg.KeyboardButtonURL:
					r = append(r, Button{Text: v.Text, URL: v.URL})
				}
			}
			if len(r) > 0 {
				m.Buttons = append(m.Buttons, r)
			}
		}
	}
	return m
}

// fileOf devuelve el adjunto descargable del mensaje (documento, vídeo, audio
// o foto). Los stickers animados del bot no cuentan como archivo.
func fileOf(msg *tg.Message) *File {
	switch media := msg.Media.(type) {
	case *tg.MessageMediaDocument:
		doc, ok := media.Document.(*tg.Document)
		if !ok {
			return nil
		}
		f := &File{Size: doc.Size}
		for _, a := range doc.Attributes {
			switch v := a.(type) {
			case *tg.DocumentAttributeFilename:
				f.Name = v.FileName
			case *tg.DocumentAttributeSticker:
				return nil
			}
		}
		if doc.MimeType == "application/x-tgsticker" {
			return nil
		}
		if f.Name == "" {
			f.Name = "file"
		}
		return f
	case *tg.MessageMediaPhoto:
		if _, ok := media.Photo.(*tg.Photo); ok {
			return &File{Name: "photo.jpg"}
		}
	}
	return nil
}
