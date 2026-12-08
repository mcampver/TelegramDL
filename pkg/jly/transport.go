package jly

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"

	"github.com/gotd/td/tg"

	"tgdown/pkg/telegram"
)

// ClientTransport habla con el bot usando la sesión de usuario de tgdown.
type ClientTransport struct {
	CM *telegram.ClientManager
}

var errNotConnected = errors.New("jly: Telegram client not connected")

func (t ClientTransport) raw() (*tg.Client, error) {
	if t.CM == nil {
		return nil, errNotConnected
	}
	raw := t.CM.RawClient()
	if raw == nil {
		return nil, errNotConnected
	}
	return raw, nil
}

func (t ClientTransport) peer(ctx context.Context, botID int64) (tg.InputPeerClass, error) {
	hash, ok := t.CM.GetUserAccessHash(botID)
	if !ok {
		if _, err := t.CM.ResolveUsername(ctx, BotUsername); err != nil {
			return nil, err
		}
		hash, _ = t.CM.GetUserAccessHash(botID)
	}
	return &tg.InputPeerUser{UserID: botID, AccessHash: hash}, nil
}

// ResolveBot devuelve el ID de usuario de @JLySearch_bot.
func (t ClientTransport) ResolveBot(ctx context.Context) (int64, error) {
	if _, err := t.raw(); err != nil {
		return 0, err
	}
	if err := t.CM.WaitReady(ctx); err != nil {
		return 0, err
	}
	return t.CM.ResolveUsername(ctx, BotUsername)
}

// Send manda un mensaje de texto al bot y devuelve el mensaje enviado.
func (t ClientTransport) Send(ctx context.Context, botID int64, text string) (*tg.Message, error) {
	raw, err := t.raw()
	if err != nil {
		return nil, err
	}
	peer, err := t.peer(ctx, botID)
	if err != nil {
		return nil, err
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	upd, err := raw.MessagesSendMessage(ctx, &tg.MessagesSendMessageRequest{
		Peer:     peer,
		Message:  text,
		RandomID: int64(binary.LittleEndian.Uint64(b[:])),
	})
	if err != nil {
		return nil, err
	}
	// Telegram responde con UpdateShortSentMessage: trae el ID y la fecha, no
	// el mensaje entero. Se reconstruye lo justo para pintarlo ya.
	if short, ok := upd.(*tg.UpdateShortSentMessage); ok {
		return &tg.Message{
			ID:      short.ID,
			Out:     true,
			Date:    short.Date,
			Message: text,
			PeerID:  &tg.PeerUser{UserID: botID},
		}, nil
	}
	return nil, nil
}

// History devuelve los últimos limit mensajes del chat con el bot.
func (t ClientTransport) History(ctx context.Context, botID int64, limit int) ([]*tg.Message, error) {
	raw, err := t.raw()
	if err != nil {
		return nil, err
	}
	peer, err := t.peer(ctx, botID)
	if err != nil {
		return nil, err
	}
	res, err := raw.MessagesGetHistory(ctx, &tg.MessagesGetHistoryRequest{Peer: peer, Limit: limit})
	if err != nil {
		return nil, err
	}
	var list []tg.MessageClass
	switch v := res.(type) {
	case *tg.MessagesMessages:
		list = v.Messages
	case *tg.MessagesMessagesSlice:
		list = v.Messages
	}
	out := make([]*tg.Message, 0, len(list))
	for _, m := range list {
		if msg, ok := m.(*tg.Message); ok {
			out = append(out, msg)
		}
	}
	return out, nil
}

// Callback pulsa un botón inline y devuelve el texto de respuesta del bot, si
// lo hay.
func (t ClientTransport) Callback(ctx context.Context, botID int64, msgID int, data []byte) (string, error) {
	raw, err := t.raw()
	if err != nil {
		return "", err
	}
	peer, err := t.peer(ctx, botID)
	if err != nil {
		return "", err
	}
	ans, err := raw.MessagesGetBotCallbackAnswer(ctx, &tg.MessagesGetBotCallbackAnswerRequest{
		Peer:  peer,
		MsgID: msgID,
		Data:  data,
	})
	if err != nil {
		return "", err
	}
	if ans == nil {
		return "", nil
	}
	return ans.Message, nil
}
