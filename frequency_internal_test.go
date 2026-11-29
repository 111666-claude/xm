package xm

import (
	"math"
	"testing"
)

func TestAmigaPeriodTable(t *testing.T) {
	// The C-4 note (the 0-based note 48) must have the 1712 period.
	if got := amigaPeriod(48, 0); got != 1712 {
		t.Fatalf("C-4 period: got %d, want 1712", got)
	}
	// Every octave halves the period.
	for octave := 0; octave < 4; octave++ {
		note := 48 - octave*12
		want := uint16(1712 << octave)
		if got := amigaPeriod(float64(note), 0); got != want {
			t.Fatalf("note %d period: got %d, want %d", note, got, want)
		}
	}
	// The finetune shifts the pitch without changing the octave.
	// The finetune range covers two semitones.
	low := float64(amigaPeriod(48, -16))
	high := float64(amigaPeriod(48, 15))
	if !(high < low) {
		t.Fatalf("the finetune does not change the period: low=%f high=%f", low, high)
	}
	ratio := low / high
	const nearlyTwoSemitones = 1.122462048309373
	if math.Abs(ratio-nearlyTwoSemitones) > 0.01 {
		t.Fatalf("the finetune range is not two semitones: ratio %f", ratio)
	}
}

func TestAmigaPeriodBounds(t *testing.T) {
	// The out-of-range note indexes must not panic and must produce
	// a positive period.
	indexes := []float64{-1000, -1, 0, 119, 120, 1000}
	for _, note := range indexes {
		for _, finetune := range []int{-128, -16, 0, 15, 127} {
			if got := amigaPeriod(note, finetune); got == 0 {
				t.Fatalf("note=%f finetune=%d: zero period", note, finetune)
			}
		}
	}
}

func TestAmigaFrequency(t *testing.T) {
	// The 1712 period corresponds to the C-4 note at 8363 Hz.
	if got := amigaFrequency(1712); got != 8363 {
		t.Fatalf("C-4 frequency: got %f, want 8363", got)
	}
	// Half the period is an octave higher.
	if got := amigaFrequency(856); math.Abs(got-2*8363) > 1e-9 {
		t.Fatalf("the octave frequency is wrong: %f", got)
	}
	// A zero or negative period must give a zero frequency instead of Inf/NaN.
	for _, period := range []float64{0, -1, -1712} {
		if got := amigaFrequency(period); got != 0 {
			t.Fatalf("period %f frequency: got %f, want 0", period, got)
		}
	}
}

func TestCalcNotePeriodModes(t *testing.T) {
	inst := &instrument{
		relativeNote: 0,
		finetune:     0,
	}

	// The C-4 note is the 1-based note 49.
	if got := calcNotePeriod(true, 49, inst); got != 4608 {
		t.Fatalf("linear C-4 period: got %f, want 4608", got)
	}
	if got := calcNotePeriod(false, 49, inst); got != 1712 {
		t.Fatalf("amiga C-4 period: got %f, want 1712", got)
	}

	// The frequencies must match even though the periods are different.
	linearHz := linearFrequency(calcNotePeriod(true, 49, inst))
	amigaHz := amigaFrequency(calcNotePeriod(false, 49, inst))
	if math.Abs(linearHz-amigaHz) > 1e-9 {
		t.Fatalf("the C-4 frequencies differ: linear=%f amiga=%f", linearHz, amigaHz)
	}

	// The relative note must transpose in both modes.
	inst.relativeNote = 12
	linearUp := linearFrequency(calcNotePeriod(true, 49, inst))
	amigaUp := amigaFrequency(calcNotePeriod(false, 49, inst))
	if math.Abs(linearUp/linearHz-2) > 1e-9 {
		t.Fatalf("the linear relative note is wrong: %f", linearUp/linearHz)
	}
	if math.Abs(amigaUp/amigaHz-2) > 0.01 {
		t.Fatalf("the amiga relative note is wrong: %f", amigaUp/amigaHz)
	}
}

func TestPeriodFrequencyModes(t *testing.T) {
	// A small mod-free stream object is enough to exercise the helpers.
	s := &Stream{module: module{linearFreqTable: true, sampleRate: 44100}}

	// The linear mode: the base period is unchanged with a zero offset.
	if got := s.periodFrequency(4608, 0); math.Abs(got-8363) > 1e-9 {
		t.Fatalf("linear base frequency: %f", got)
	}
	// The +12 semitones offset doubles the frequency.
	if got := s.periodFrequency(4608, 12); math.Abs(got-2*8363) > 1e-6 {
		t.Fatalf("linear octave frequency: %f", got)
	}

	s.module.linearFreqTable = false
	if got := s.periodFrequency(1712, 0); math.Abs(got-8363) > 1e-9 {
		t.Fatalf("amiga base frequency: %f", got)
	}
	if got := s.periodFrequency(1712, 12); math.Abs(got-2*8363) > 1e-6 {
		t.Fatalf("amiga octave frequency: %f", got)
	}

	// The extreme offsets must stay finite.
	for _, offset := range []float64{-1000, -12, 0, 12, 1000} {
		if got := s.periodFrequency(1712, offset); math.IsNaN(got) || math.IsInf(got, 0) {
			t.Fatalf("offset %f: non-finite frequency %f", offset, got)
		}
	}
}

func TestChannelNextSampleBounds(t *testing.T) {
	samples := make([]int16, 8)
	for i := range samples {
		samples[i] = 100
	}
	ch := streamChannel{
		inst: &instrument{
			samples:    samples,
			loopEnd:    8,
			loopLength: 8,
		},
		sampleStep: 0.5,
	}
	for i := 0; i < 100; i++ {
		ch.NextSample()
		if ch.sampleOffset < 0 || ch.sampleOffset >= 8 {
			t.Fatalf("the sample offset is out of bounds: %f", ch.sampleOffset)
		}
	}

	// A huge step must not hang or go out of bounds.
	ch.sampleOffset = 0
	ch.sampleStep = 1e9
	for i := 0; i < 10; i++ {
		ch.NextSample()
		if ch.sampleOffset < 0 || ch.sampleOffset >= 8 {
			t.Fatalf("the sample offset is out of bounds (huge step): %f", ch.sampleOffset)
		}
	}

	// A non-finite step must not corrupt the state.
	ch.sampleOffset = 2
	ch.sampleStep = math.Inf(1)
	ch.NextSample()
	if ch.sampleOffset != 2 {
		t.Fatalf("the infinite step moved the offset: %f", ch.sampleOffset)
	}
	ch.sampleStep = math.NaN()
	ch.NextSample()
	if math.IsNaN(ch.sampleOffset) || ch.sampleOffset < 0 || ch.sampleOffset >= 8 {
		t.Fatalf("the NaN step corrupted the offset: %f", ch.sampleOffset)
	}
}
