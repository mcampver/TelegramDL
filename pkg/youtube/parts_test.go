package youtube

import (
	"errors"
	"math"
	"testing"
)

const gb = int64(1) << 30

func TestPlanPartsTwentyGBInTwoGBParts(t *testing.T) {
	duration := 7200.0
	parts, err := PlanParts(duration, 20*gb, 2*gb)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 10 {
		t.Fatalf("got %d parts, want 10", len(parts))
	}
	var sum int64
	for i, p := range parts {
		if p.Index != i+1 || p.Count != 10 {
			t.Errorf("part %d numbering: %+v", i, p)
		}
		if math.Abs((p.End-p.Start)-720) > 0.001 {
			t.Errorf("part %d lasts %.3fs, want 720", p.Index, p.End-p.Start)
		}
		if i > 0 && p.Start != parts[i-1].End {
			t.Errorf("gap or overlap between part %d and %d", i, i+1)
		}
		sum += p.EstBytes
	}
	if parts[0].Start != 0 || parts[9].End != duration {
		t.Errorf("parts must cover [0, duration]: %v..%v", parts[0].Start, parts[9].End)
	}
	if sum != 20*gb {
		t.Errorf("estimated sizes add up to %d, want %d", sum, 20*gb)
	}
}

func TestPlanPartsRoundsUpAndLastTakesRemainder(t *testing.T) {
	// 5 GB en partes de 2 GB: 3 partes, no 2.
	parts, err := PlanParts(1000, 5*gb, 2*gb)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) != 3 {
		t.Fatalf("got %d parts, want 3", len(parts))
	}
	if parts[2].End != 1000 {
		t.Errorf("last part must end at the exact duration, got %v", parts[2].End)
	}
	// Duración que no divide exacto: la suma sigue cuadrando.
	parts, _ = PlanParts(1000.3, 7*gb+13, gb)
	var sum int64
	for _, p := range parts {
		sum += p.EstBytes
	}
	if sum != 7*gb+13 || parts[len(parts)-1].End != 1000.3 {
		t.Errorf("sum=%d end=%v", sum, parts[len(parts)-1].End)
	}
}

func TestPlanPartsSmallVideoIsOnePart(t *testing.T) {
	parts, err := PlanParts(300, 500<<20, 2*gb)
	if err != nil || len(parts) != 1 {
		t.Fatalf("got %v, %v", parts, err)
	}
	if parts[0].Start != 0 || parts[0].End != 300 || parts[0].EstBytes != 500<<20 {
		t.Fatalf("single part: %+v", parts[0])
	}
}

func TestPlanPartsCaps(t *testing.T) {
	// 60 s con partes de 1 MB pediría 1000 partes: el mínimo de 10 s por parte lo deja en 6.
	parts, _ := PlanParts(60, 1000<<20, 1<<20)
	if len(parts) != 6 {
		t.Errorf("MinPartSeconds cap: got %d parts, want 6", len(parts))
	}
	// Vídeo larguísimo con partes diminutas: nunca más de MaxParts.
	parts, _ = PlanParts(100000, 100*gb, 1<<20)
	if len(parts) != MaxParts {
		t.Errorf("MaxParts cap: got %d", len(parts))
	}
	// Vídeo de menos de 10 s: una parte, no cero.
	parts, _ = PlanParts(4, 10<<20, 1<<20)
	if len(parts) != 1 {
		t.Errorf("tiny video: got %d parts", len(parts))
	}
}

func TestPlanPartsErrors(t *testing.T) {
	if _, err := PlanParts(0, gb, gb); !errors.Is(err, ErrUnknownDuration) {
		t.Errorf("zero duration: %v", err)
	}
	if _, err := PlanParts(math.NaN(), gb, gb); !errors.Is(err, ErrUnknownDuration) {
		t.Errorf("NaN duration: %v", err)
	}
	if _, err := PlanParts(10, 0, gb); !errors.Is(err, ErrUnknownSize) {
		t.Errorf("zero size: %v", err)
	}
	if _, err := PlanParts(10, gb, 0); !errors.Is(err, ErrInvalidPartSize) {
		t.Errorf("zero part size: %v", err)
	}
}

func TestSectionArg(t *testing.T) {
	parts, _ := PlanParts(100, 3*gb, gb)
	got := []string{parts[0].SectionArg(), parts[1].SectionArg(), parts[2].SectionArg()}
	want := []string{"*0.000-33.333", "*33.333-66.667", "*66.667-inf"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("part %d: %q, want %q", i+1, got[i], want[i])
		}
	}
}
