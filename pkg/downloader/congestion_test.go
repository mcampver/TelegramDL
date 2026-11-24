package downloader

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/rpc"
	"github.com/gotd/td/tg"

	"tgdown/pkg/telegram"
)

// fakeClock permite mover el tiempo del limitador a mano.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time          { return c.t }
func (c *fakeClock) advance(d time.Duration) { c.t = c.t.Add(d) }
func newTestLimiter(min, max int) (*adaptiveLimiter, *fakeClock) {
	clk := &fakeClock{t: time.Unix(1_700_000_000, 0)}
	l := newAdaptiveLimiter(min, max)
	l.now = clk.now
	return l, clk
}

func TestAdaptiveLimiterBloqueaEnElLimite(t *testing.T) {
	l, _ := newTestLimiter(1, 2)
	ctx := context.Background()
	if err := l.acquire(ctx); err != nil {
		t.Fatal(err)
	}
	if err := l.acquire(ctx); err != nil {
		t.Fatal(err)
	}

	got := make(chan error, 1)
	go func() { got <- l.acquire(ctx) }()
	select {
	case <-got:
		t.Fatal("la tercera ranura no debe concederse con límite 2")
	case <-time.After(50 * time.Millisecond):
	}

	l.release()
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("release debe despertar a quien espera")
	}
}

func TestAdaptiveLimiterRespetaCancelacion(t *testing.T) {
	l, _ := newTestLimiter(1, 1)
	if err := l.acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := l.acquire(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("esperaba DeadlineExceeded, obtuve %v", err)
	}
}

func TestAdaptiveLimiterReduceAMitadConPausaYSuelo(t *testing.T) {
	l, clk := newTestLimiter(4, 64)

	if ch := l.observe(slowBlockThreshold); !ch.changed || ch.current != 32 || ch.previous != 64 {
		t.Fatalf("un bloque lento debe bajar 64→32, obtuve %+v", ch)
	}
	// Los demás bloques que ya iban en vuelo llegan lentos a la vez: dentro
	// de la pausa no deben seguir recortando.
	for i := 0; i < 10; i++ {
		if ch := l.observe(20 * time.Second); ch.changed {
			t.Fatalf("dentro de la pausa no se recorta otra vez: %+v", ch)
		}
	}
	for _, want := range []int{16, 8, 4, 4} {
		clk.advance(congestionCooldown)
		l.congested()
		if got := l.current(); got != want {
			t.Fatalf("límite tras recorte: got %d want %d", got, want)
		}
	}
}

func TestAdaptiveLimiterRecuperaDeUnoEnUno(t *testing.T) {
	l, _ := newTestLimiter(4, 8)
	l.congested() // 8 → 4
	if l.current() != 4 {
		t.Fatalf("got %d", l.current())
	}
	// Hacen falta «límite» bloques rápidos para subir uno.
	for i := 0; i < 3; i++ {
		if ch := l.observe(time.Second); ch.changed {
			t.Fatalf("subió antes de tiempo en el bloque %d", i)
		}
	}
	if ch := l.observe(time.Second); !ch.changed || ch.current != 5 {
		t.Fatalf("esperaba 4→5, obtuve %+v", ch)
	}
	for i := 0; i < 100; i++ {
		l.observe(time.Second)
	}
	if l.current() != 8 {
		t.Fatalf("no debe pasar del máximo: got %d", l.current())
	}
}

func TestIsAckTimeout(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{&rpc.RetryLimitReachedErr{Retries: 5}, true},
		{fmt.Errorf("invoke pool: rpcDoRequest: retryUntilAck: %w", &rpc.RetryLimitReachedErr{Retries: 5}), true},
		{errors.New("get next chunk: invoke pool: rpcDoRequest: retryUntilAck: retry limit reached after 5 attempts"), true},
		{context.Canceled, false},
		{errors.New("FLOOD_WAIT (30)"), false},
	}
	for _, c := range cases {
		if got := isAckTimeout(c.err); got != c.want {
			t.Errorf("isAckTimeout(%v) = %v, want %v", c.err, got, c.want)
		}
	}
}

// TestControlConvergeEnEnlaceLento simula el enlace que rompía las descargas
// (unos 2,8 MB/s a través de una VPN con pérdidas): con el límite fijo en 64
// bloques de 512 KB cada bloque tardaba ~11 s en llegar, por encima del
// umbral. El control debe bajar hasta que la cola quepa en el umbral y no
// oscilar por debajo del suelo. En un enlace rápido debe quedarse en el
// máximo, sin perder rendimiento.
func TestControlConvergeEnEnlaceLento(t *testing.T) {
	const blockMB = 0.5
	for _, tc := range []struct {
		name      string
		linkMBps  float64
		wantAtMax bool
	}{
		{"vpn-wifi-lenta", 2.8, false},
		{"wifi-muy-mala", 0.3, false},
		{"fibra", 60, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l, clk := newTestLimiter(minInFlightBlocks, 64)
			const rounds, steady = 400, 200
			var worst time.Duration
			minLimit := l.current()
			for round := 0; round < rounds; round++ {
				// Con n bloques en cola, cada uno tarda lo que tarda en
				// vaciarse la cola entera.
				n := l.current()
				latency := time.Duration(float64(n) * blockMB / tc.linkMBps * float64(time.Second))
				for i := 0; i < n; i++ {
					l.observe(latency)
				}
				clk.advance(latency)
				if round >= rounds-steady {
					if latency > worst {
						worst = latency
					}
					if n < minLimit {
						minLimit = n
					}
				}
			}
			if tc.wantAtMax {
				if l.current() != 64 {
					t.Fatalf("en un enlace rápido el límite debe quedarse en 64, quedó en %d", l.current())
				}
				return
			}
			if minLimit < minInFlightBlocks {
				t.Fatalf("el límite bajó del suelo: %d", minLimit)
			}
			// La propiedad que importa: ya asentado, ningún bloque espera lo
			// bastante para que gotd lo reenvíe. Con 64 fijos esperaban ~11 s
			// a 2,8 MB/s y ~107 s a 0,3 MB/s.
			if worst >= telegram.AckRetryInterval {
				t.Fatalf("un bloque tardó %s, alcanza el reenvío de gotd (%s)", worst, telegram.AckRetryInterval)
			}
			// Y no se hunde al suelo cuando la red da para más.
			if tc.linkMBps > 1 && minLimit <= minInFlightBlocks {
				t.Fatalf("el límite se hundió al suelo (%d) en un enlace de %.1f MB/s", minLimit, tc.linkMBps)
			}
		})
	}
}

// fakeInvoker hace de Telegram para blockClient: falla con
// RetryLimitReachedErr las primeras failures llamadas y luego devuelve un
// bloque.
type fakeInvoker struct {
	failures int32
	calls    int32
	err      error
}

func (f *fakeInvoker) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	n := atomic.AddInt32(&f.calls, 1)
	if n <= atomic.LoadInt32(&f.failures) {
		if f.err != nil {
			return f.err
		}
		return fmt.Errorf("rpcDoRequest: retryUntilAck: %w", &rpc.RetryLimitReachedErr{Retries: 5})
	}
	var buf bin.Buffer
	if err := (&tg.UploadFile{Type: &tg.StorageFileUnknown{}, Bytes: []byte("ok")}).Encode(&buf); err != nil {
		return err
	}
	return output.Decode(&buf)
}

func withTestLimiter(t *testing.T, l *adaptiveLimiter) {
	t.Helper()
	prev := inFlightBlocks
	inFlightBlocks = l
	t.Cleanup(func() { inFlightBlocks = prev })
}

// TestBlockClientReintentaTrasRetryLimit es la regresión del corte: antes un
// solo «retry limit reached» tiraba abajo la descarga entera.
func TestBlockClientReintentaTrasRetryLimit(t *testing.T) {
	l, _ := newTestLimiter(minInFlightBlocks, 64)
	withTestLimiter(t, l)

	inv := &fakeInvoker{failures: 2}
	c := wrapClient(tg.NewClient(inv), nil)
	resp, err := c.UploadGetFile(context.Background(), &tg.UploadGetFileRequest{Offset: 4718592, Limit: 512 * 1024})
	if err != nil {
		t.Fatalf("el bloque debe recuperarse tras 2 fallos de confirmación: %v", err)
	}
	if file, ok := resp.(*tg.UploadFile); !ok || string(file.Bytes) != "ok" {
		t.Fatalf("respuesta inesperada: %#v", resp)
	}
	if got := atomic.LoadInt32(&inv.calls); got != 3 {
		t.Fatalf("esperaba 3 llamadas, hubo %d", got)
	}
	if l.current() >= 64 {
		t.Fatalf("el fallo de confirmación debe reducir el límite, sigue en %d", l.current())
	}
	if l.inFlight != 0 {
		t.Fatalf("se perdieron ranuras: inFlight=%d", l.inFlight)
	}
}

func TestBlockClientSeRindeTrasMaxAckTimeouts(t *testing.T) {
	l, _ := newTestLimiter(minInFlightBlocks, 64)
	withTestLimiter(t, l)

	inv := &fakeInvoker{failures: 1000}
	c := wrapClient(tg.NewClient(inv), nil)
	_, err := c.UploadGetFile(context.Background(), &tg.UploadGetFileRequest{Limit: 512 * 1024})
	if !isAckTimeout(err) {
		t.Fatalf("esperaba el error de confirmación, obtuve %v", err)
	}
	if got, want := atomic.LoadInt32(&inv.calls), int32(maxAckTimeoutRetries+1); got != want {
		t.Fatalf("llamadas: got %d want %d (el bucle debe estar acotado)", got, want)
	}
}

func TestBlockClientNoReintentaOtrosErrores(t *testing.T) {
	l, _ := newTestLimiter(minInFlightBlocks, 64)
	withTestLimiter(t, l)

	inv := &fakeInvoker{failures: 1000, err: errors.New("FILE_REFERENCE_EXPIRED")}
	c := wrapClient(tg.NewClient(inv), nil)
	if _, err := c.UploadGetFile(context.Background(), &tg.UploadGetFileRequest{}); err == nil {
		t.Fatal("esperaba error")
	}
	if got := atomic.LoadInt32(&inv.calls); got != 1 {
		t.Fatalf("un error que no es de confirmación no se reintenta: %d llamadas", got)
	}
	if l.current() != 64 {
		t.Fatalf("un error ajeno a la red no debe tocar el límite: %d", l.current())
	}
}
