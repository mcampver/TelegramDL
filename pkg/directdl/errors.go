package directdl

import (
	"errors"
	"strings"

	"tgdown/pkg/i18n"
)

// UserMessage traduce un error del servicio al texto del panel.
func UserMessage(err error) string {
	if err == nil {
		return ""
	}
	msg := userMessage(err)
	// Si el servidor explicó el motivo, va detrás entre comillas.
	var se serverError
	if errors.As(err, &se) && !strings.Contains(msg, se.text) {
		msg += " («" + se.text + "»)"
	}
	return msg
}

func userMessage(err error) string {
	switch {
	case errors.Is(err, ErrInvalidURL):
		return i18n.T("direct.errInvalidURL")
	case errors.Is(err, ErrForbidden):
		return i18n.T("direct.errForbidden")
	case errors.Is(err, ErrBlockedAddress):
		return i18n.T("direct.errBlocked")
	case errors.Is(err, ErrStalled):
		return i18n.T("direct.errStalled")
	case errors.Is(err, ErrQueueFull):
		return i18n.T("direct.errQueueFull")
	case errors.Is(err, ErrNotFile):
		return i18n.T("direct.errNotFile")
	case errors.Is(err, ErrExpired):
		return i18n.T("direct.errExpired")
	}
	return err.Error()
}

// permanentError: no se arregla reintentando; el motor lo reconoce por el
// método Permanent (downloader/retry.go). Su texto es el traducido.
type permanentError struct{ err error }

func (p permanentError) Error() string   { return UserMessage(p.err) }
func (p permanentError) Unwrap() error   { return p.err }
func (p permanentError) Permanent() bool { return true }

func permanent(err error) error { return permanentError{err: err} }

// localizedError: reintentable, con el texto traducido.
type localizedError struct{ err error }

func (l localizedError) Error() string { return UserMessage(l.err) }
func (l localizedError) Unwrap() error { return l.err }

func localized(err error) error { return localizedError{err: err} }
