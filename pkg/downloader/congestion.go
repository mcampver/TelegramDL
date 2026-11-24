package downloader

// Límite adaptativo de bloques en vuelo.
//
// Pedir a Telegram más bloques de los que el enlace puede traer no acelera
// nada: las respuestas se amontonan en las conexiones TCP y cada bloque tarda
// tanto como tarde en vaciarse la cola que tiene delante. En una conexión de
// fibra 64 bloques de 512 KB (32 MB) bajan en un par de segundos; en una wifi
// pública o a través de una VPN con pérdidas pueden tardar más de medio
// minuto, que es más de lo que gotd espera la confirmación de una petición, y
// la descarga se corta con «retry limit reached».
//
// La solución es la misma que usa TCP para su ventana (AIMD): se mide cuánto
// tarda cada bloque y, si tarda demasiado, se divide el número de bloques
// simultáneos a la mitad; mientras llegan rápidos, se recupera de uno en uno.
// En redes rápidas el límite se queda en el máximo y nada cambia.

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/rpc"
)

const (
	// minInFlightBlocks es el suelo: incluso en la peor red se mantienen
	// unos pocos bloques en vuelo para no desperdiciar la latencia.
	minInFlightBlocks = 4

	// slowBlockThreshold es el tiempo a partir del cual un bloque se considera
	// señal de cola: con 512 KB equivale a menos de 64 KB/s por petición. Va
	// muy por debajo del primer reintento de gotd (telegram.AckRetryInterval)
	// para reaccionar antes de que se reenvíe nada.
	slowBlockThreshold = 8 * time.Second

	// congestionCooldown separa dos reducciones seguidas. Cuando la cola está
	// llena, todos los bloques que ya iban en vuelo llegan lentos a la vez; sin
	// esta pausa una sola congestión vaciaría el límite hasta el suelo.
	congestionCooldown = 5 * time.Second
)

// adaptiveLimiter es un semáforo cuyo tamaño cambia con la red.
type adaptiveLimiter struct {
	mu        sync.Mutex
	limit     int
	max       int
	min       int
	inFlight  int
	fastCount int
	lastCut   time.Time
	wake      chan struct{}
	now       func() time.Time
}

func newAdaptiveLimiter(min, max int) *adaptiveLimiter {
	if min < 1 {
		min = 1
	}
	if max < min {
		max = min
	}
	return &adaptiveLimiter{
		limit: max,
		max:   max,
		min:   min,
		wake:  make(chan struct{}),
		now:   time.Now,
	}
}

// acquire espera una ranura libre o a que se cancele ctx.
func (l *adaptiveLimiter) acquire(ctx context.Context) error {
	for {
		l.mu.Lock()
		if l.inFlight < l.limit {
			l.inFlight++
			l.mu.Unlock()
			return nil
		}
		wake := l.wake
		l.mu.Unlock()

		select {
		case <-wake:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// release devuelve una ranura y despierta a quien espere.
func (l *adaptiveLimiter) release() {
	l.mu.Lock()
	if l.inFlight > 0 {
		l.inFlight--
	}
	l.broadcastLocked()
	l.mu.Unlock()
}

func (l *adaptiveLimiter) broadcastLocked() {
	close(l.wake)
	l.wake = make(chan struct{})
}

// limitChange describe un cambio del límite para poder registrarlo.
type limitChange struct {
	changed  bool
	previous int
	current  int
}

// observe registra lo que tardó un bloque que llegó bien. Si fue lento, el
// límite se reduce a la mitad (como mucho una vez por congestionCooldown); si
// fue rápido, cada «límite» bloques rápidos seguidos lo suben en uno.
func (l *adaptiveLimiter) observe(elapsed time.Duration) limitChange {
	if elapsed >= slowBlockThreshold {
		return l.congested()
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.limit >= l.max {
		l.fastCount = 0
		return limitChange{previous: l.limit, current: l.limit}
	}
	l.fastCount++
	if l.fastCount < l.limit {
		return limitChange{previous: l.limit, current: l.limit}
	}
	l.fastCount = 0
	previous := l.limit
	l.limit++
	l.broadcastLocked()
	return limitChange{changed: true, previous: previous, current: l.limit}
}

// congested divide el límite a la mitad, respetando el suelo y la pausa
// entre reducciones.
func (l *adaptiveLimiter) congested() limitChange {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	previous := l.limit
	l.fastCount = 0
	if !l.lastCut.IsZero() && now.Sub(l.lastCut) < congestionCooldown {
		return limitChange{previous: previous, current: previous}
	}
	next := l.limit / 2
	if next < l.min {
		next = l.min
	}
	if next == l.limit {
		return limitChange{previous: previous, current: previous}
	}
	l.limit = next
	l.lastCut = now
	return limitChange{changed: true, previous: previous, current: next}
}

// current devuelve el límite vigente.
func (l *adaptiveLimiter) current() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.limit
}

// isAckTimeout indica que gotd dejó de esperar la confirmación de una
// petición (rpc.RetryLimitReachedErr). En una descarga casi siempre significa
// cola en la red, no que Telegram haya rechazado nada.
func isAckTimeout(err error) bool {
	if err == nil {
		return false
	}
	var retryErr *rpc.RetryLimitReachedErr
	if errors.As(err, &retryErr) {
		return true
	}
	return strings.Contains(err.Error(), "retry limit reached")
}
