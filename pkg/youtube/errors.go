package youtube

import (
	"errors"

	"tgdown/pkg/i18n"
)

// UserMessage traduce un error del servicio al texto que ve el usuario en el
// panel. Los errores sin traducción (mensajes de yt-dlp) se devuelven tal cual.
func UserMessage(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, ErrNotInstalled):
		return i18n.T("youtube.errNotInstalled")
	case errors.Is(err, ErrFFmpegMissing):
		return i18n.T("youtube.errFFmpeg")
	case errors.Is(err, ErrInvalidURL):
		return i18n.T("youtube.errInvalidURL")
	case errors.Is(err, ErrIPBlocked):
		return i18n.T("youtube.errIPBlocked")
	case errors.Is(err, ErrBotCheck):
		return i18n.T("youtube.errBotCheck")
	case errors.Is(err, ErrCookies):
		return i18n.T("youtube.errCookies")
	case errors.Is(err, ErrForbidden):
		return i18n.T("youtube.errForbidden")
	case errors.Is(err, ErrStalled):
		return i18n.T("youtube.errStalled", int(stallTimeout.Minutes()))
	case errors.Is(err, ErrUnknownFormat):
		return i18n.T("youtube.errUnknownFormat")
	case errors.Is(err, ErrLive):
		return i18n.T("youtube.errLive")
	case errors.Is(err, ErrNoFormats):
		return i18n.T("youtube.errNoFormats")
	case errors.Is(err, ErrQueueFull):
		return i18n.T("youtube.errQueueFull")
	case errors.Is(err, ErrInvalidPartSize):
		return i18n.T("youtube.errPartSize", MinPartSizeMB)
	case errors.Is(err, ErrUnknownDuration), errors.Is(err, ErrUnknownSize):
		return i18n.T("youtube.errUnknownDuration")
	case errors.Is(err, ErrChecksum):
		return i18n.T("youtube.errChecksum")
	}
	return err.Error()
}

// permanentError marca errores que no se arreglan reintentando; el motor lo
// reconoce por el método Permanent (ver downloader/retry.go). Su texto es el
// traducido, porque es lo que el motor guarda en el historial.
type permanentError struct{ err error }

func (p permanentError) Error() string   { return UserMessage(p.err) }
func (p permanentError) Unwrap() error   { return p.err }
func (p permanentError) Permanent() bool { return true }

func permanent(err error) error { return permanentError{err: err} }

// localizedError es un error reintentable cuyo texto es el traducido (el que
// el motor guarda en el historial si al final falla).
type localizedError struct{ err error }

func (l localizedError) Error() string { return UserMessage(l.err) }
func (l localizedError) Unwrap() error { return l.err }

func localized(err error) error { return localizedError{err: err} }
