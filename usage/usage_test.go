package usage

import "testing"

func TestSample(t *testing.T) {
	s := NewSampler()
	x := 0
	for i := 0; i < 20_000_000; i++ {
		x += i
	}
	_ = x
	snap := s.Sample()
	if snap.Mem == 0 || snap.Goroutines == 0 || snap.CPUTime <= 0 {
		t.Fatalf("implausible snapshot: %+v", snap)
	}
}
