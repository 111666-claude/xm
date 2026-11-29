package xm

import (
	"errors"
	"io"
	"math"
	"testing"

	"github.com/quasilyte/xm/xmfile"
)

// newTestModule builds a minimal, self-contained linear-frequency XM module
// that plays a looping sample on one channel. The pattern has numRows rows;
// when bpmRows is non-nil, the corresponding rows carry a SetBPM effect.
func newTestModule(numRows int, bpmRows map[int]uint8) *xmfile.Module {
	const (
		sampleLength = 64
		numChannels  = 1
	)

	// A looping, non-silent 8-bit delta sample.
	sampleData := make([]uint8, sampleLength)
	for i := range sampleData {
		if i%2 == 0 {
			sampleData[i] = 4
		} else {
			sampleData[i] = 252 // -4
		}
	}

	inst := xmfile.Instrument{
		VolumeFadeout: 0,
		Samples: []xmfile.InstrumentSample{{
			Length:     sampleLength,
			LoopStart:  8,
			LoopLength: sampleLength - 8,
			Volume:     64,
			Panning:    128, // centered -> both channels should be audible
			TypeFlags:  uint8(xmfile.SampleLoopForward),
			Data:       sampleData,
		}},
	}

	// A simple on/off volume envelope (it must have at least 2 points).
	inst.VolumeFlags = 1
	inst.EnvelopeVolume = []xmfile.EnvelopePoint{
		{X: 0, Y: 64},
		{X: 10, Y: 64},
	}

	notes := make([]xmfile.PatternNote, numRows)
	rows := make([]xmfile.PatternRow, numRows)
	for r := 0; r < numRows; r++ {
		n := xmfile.PatternNote{
			Note:       25,
			Instrument: 1,
			Volume:     0x40, // set volume 48
		}
		if bpm, ok := bpmRows[r]; ok {
			n.EffectType = 0x0F
			// A SetBPM effect parameter is the raw BPM value (must be > 0x1F).
			n.EffectParameter = bpm
		}
		notes[r] = n
		rows[r] = xmfile.PatternRow{Notes: []uint16{uint16(r)}}
	}

	return &xmfile.Module{
		Flags:          1, // linear frequency table
		NumChannels:    numChannels,
		NumPatterns:    1,
		NumInstruments: 1,
		PatternOrder:   []uint8{0},
		Patterns:       []xmfile.Pattern{{Rows: rows}},
		Notes:          notes,
		Instruments:    []xmfile.Instrument{inst},
	}
}

func loadTestStream(t *testing.T, rate, bpm, tempo uint) *Stream {
	t.Helper()
	m := newTestModule(8, nil)
	s := NewStream()
	if err := s.LoadModule(m, LoadModuleConfig{
		SampleRate: rate,
		BPM:        bpm,
		Tempo:      tempo,
	}); err != nil {
		t.Fatalf("LoadModule(rate=%d): %v", rate, err)
	}
	return s
}

// readAll renders the whole stream and returns the produced PCM bytes.
func readAll(t *testing.T, s *Stream) []byte {
	t.Helper()
	// Allocate room for several nominal ticks; a slow-down BPM effect makes
	// individual ticks larger, so a single-tick buffer would be too small.
	buf := make([]byte, s.GetInfo().BytesPerTick*8)
	var out []byte
	for {
		n, err := s.Read(buf)
		out = append(out, buf[:n]...)
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		if n == 0 {
			t.Fatalf("Read made no progress without EOF")
		}
	}
}

func TestValidateSampleRate(t *testing.T) {
	tests := []struct {
		name    string
		rate    uint
		want    uint
		wantErr bool
	}{
		{name: "zero defaults to 44100", rate: 0, want: 44100},
		{name: "32000", rate: 32000, want: 32000},
		{name: "44100", rate: 44100, want: 44100},
		{name: "48000", rate: 48000, want: 48000},
		{name: "reject 11025", rate: 11025, wantErr: true},
		{name: "reject 22050", rate: 22050, wantErr: true},
		{name: "reject 96000", rate: 96000, wantErr: true},
		{name: "reject arbitrary 40000", rate: 40000, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := validateSampleRate(tc.rate)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("validateSampleRate(%d) expected error, got %d", tc.rate, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("validateSampleRate(%d) unexpected error: %v", tc.rate, err)
			}
			if got != tc.want {
				t.Fatalf("validateSampleRate(%d) = %d, want %d", tc.rate, got, tc.want)
			}
		})
	}

	// The end-to-end load path must reject invalid rates as well.
	m := newTestModule(4, nil)
	for _, bad := range []uint{11025, 22050, 96000, 40000} {
		s := NewStream()
		if err := s.LoadModule(m, LoadModuleConfig{SampleRate: bad}); err == nil {
			t.Fatalf("LoadModule accepted invalid sample rate %d", bad)
		}
	}
}

// Test48000TickIs1000Frames checks the explicitly requested invariant:
// at 48000 Hz and 120 BPM a tick is exactly 1000 frames (4000 PCM bytes).
func Test48000TickIs1000Frames(t *testing.T) {
	s := loadTestStream(t, 48000, 120, 6)

	if got, want := s.GetInfo().BytesPerTick, uint(4000); got != want {
		t.Fatalf("BytesPerTick = %d, want %d", got, want)
	}

	info := s.GetInfo()
	buf := make([]byte, info.BytesPerTick+16)
	n, err := s.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("Read: %v", err)
	}
	if n != 4000 {
		t.Fatalf("first tick produced %d bytes, want 4000 (1000 frames)", n)
	}
	if s.tick.peekFrames() != 1000 {
		t.Fatalf("scheduled frames per tick = %d, want 1000", s.tick.peekFrames())
	}
}

// TestTickSchedulerNoDrift verifies the integer phase accumulator keeps the
// cumulative rendered time within one frame of the ideal timing forever,
// including across a BPM change.
func TestTickSchedulerNoDrift(t *testing.T) {
	for _, rate := range []uint{32000, 48000} {
		t.Run("rate", func(t *testing.T) {
			var sc tickScheduler
			sc.reset(rate, 120)

			const ticks = 10000
			var total uint
			for i := 0; i < ticks; i++ {
				f := sc.peekFrames()
				sc.commitFrames()
				total += uint(f)
			}

			ideal := float64(rate) / (120 * 0.4) * ticks
			if diff := math.Abs(float64(total) - ideal); diff >= 1.0 {
				t.Fatalf("rate=%d: cumulative drift %f frames after %d ticks", rate, diff, ticks)
			}

			// A BPM change restarts the phase but stays drift-free.
			sc.setBPM(137)
			total = 0
			for i := 0; i < ticks; i++ {
				f := sc.peekFrames()
				sc.commitFrames()
				total += uint(f)
			}
			ideal = float64(rate) / (137 * 0.4) * ticks
			if diff := math.Abs(float64(total) - ideal); diff >= 1.0 {
				t.Fatalf("rate=%d bpm=137: cumulative drift %f frames", rate, diff)
			}
		})
	}
}

// Test32000TickFramesAlternate verifies fractional per-tick frame counts are
// distributed between two adjacent integer sizes instead of being rounded.
func Test32000TickFramesAlternate(t *testing.T) {
	s := loadTestStream(t, 32000, 120, 6)

	// Ideal frames per tick: 32000 / 48 = 666.666...
	seen := map[int]bool{}
	for i := 0; i < 12; i++ {
		f := s.tick.peekFrames()
		if f != 666 && f != 667 {
			t.Fatalf("tick %d scheduled %d frames, want 666 or 667", i, f)
		}
		seen[f] = true
		if !s.nextTick() {
			t.Fatalf("nextTick returned false early")
		}
		s.tick.commitFrames()
	}
	if !seen[666] || !seen[667] {
		t.Fatalf("expected both 666 and 667 frame ticks, got %v", seen)
	}

	if got, want := s.GetInfo().BytesPerTick, uint(667*pcmFrameBytes); got != want {
		t.Fatalf("nominal BytesPerTick = %d, want %d", got, want)
	}
}

// TestCrossTickTotalDuration renders whole fixed-BPM modules and checks that
// the total rendered duration matches the ideal musical duration (sub-frame).
func TestCrossTickTotalDuration(t *testing.T) {
	const (
		numRows = 8
		tempo   = 6
		bpm     = 120
	)
	totalTicks := numRows * tempo

	for _, rate := range []uint{32000, 44100, 48000} {
		s := loadTestStream(t, rate, bpm, tempo)
		pcm := readAll(t, s)
		frames := len(pcm) / pcmFrameBytes

		idealFrames := float64(rate) / (bpm * 0.4) * float64(totalTicks)
		diff := math.Abs(float64(frames) - idealFrames)

		if usesLegacyTickTiming(rate) {
			// Legacy 44100 mode keeps the historical fixed rounded tick.
			nominal := float64(rate) / (bpm * 0.4)
			wantFrames := int(math.Round(nominal)) * totalTicks
			if frames != wantFrames {
				t.Fatalf("rate=%d: frames=%d want legacy %d", rate, frames, wantFrames)
			}
		} else if diff >= 1.0 {
			t.Fatalf("rate=%d: rendered %d frames vs ideal %.3f (drift %.3f)",
				rate, frames, idealFrames, diff)
		}
	}
}

// TestBPMChangeNoDrift ensures a mid-song BPM change (both a speed-up and a
// slow-down) does not accumulate timing drift in the accurate scheduling mode.
func TestBPMChangeNoDrift(t *testing.T) {
	const (
		numRows      = 8
		tempo        = 6
		startBPM     = 120
		bpmChangeRow = 4
	)

	cases := []struct {
		name   string
		newBPM uint8
	}{
		{name: "speed up", newBPM: 140},
		{name: "slow down", newBPM: 80},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, rate := range []uint{32000, 48000} {
				// 0x0F with an argument > 0x1F is a SetBPM effect.
				m := newTestModule(numRows, map[int]uint8{bpmChangeRow: tc.newBPM})
				s := NewStream()
				if err := s.LoadModule(m, LoadModuleConfig{
					SampleRate: rate,
					BPM:        startBPM,
					Tempo:      tempo,
				}); err != nil {
					t.Fatalf("LoadModule(rate=%d): %v", rate, err)
				}

				pcm := readAll(t, s)
				frames := len(pcm) / pcmFrameBytes

				// The BPM effect applies at the start of bpmChangeRow, so rows
				// [0, bpmChangeRow) run at the old BPM and the rest at the new one.
				ticksBefore := bpmChangeRow * tempo
				ticksAfter := (numRows - bpmChangeRow) * tempo
				ideal := float64(rate)/(startBPM*0.4)*float64(ticksBefore) +
					float64(rate)/(float64(tc.newBPM)*0.4)*float64(ticksAfter)

				if diff := math.Abs(float64(frames) - ideal); diff >= 1.0 {
					t.Fatalf("rate=%d: rendered %d frames vs ideal %.3f (drift %.3f)",
						rate, frames, ideal, diff)
				}
			}
		})
	}
}

// Test44100Compatibility verifies the 44100 Hz output keeps the historical
// fixed-length tick timing (919 frames at 120 BPM) for every tick.
func Test44100Compatibility(t *testing.T) {
	s := loadTestStream(t, 44100, 120, 6)
	if !s.tick.legacyTickTiming {
		t.Fatalf("44100 Hz must use legacy tick timing")
	}
	if got, want := s.GetInfo().BytesPerTick, uint(919*pcmFrameBytes); got != want {
		t.Fatalf("44100 BytesPerTick = %d, want %d", got, want)
	}

	ticks := 0
	for s.nextTick() {
		if f := s.tick.peekFrames(); f != 919 {
			t.Fatalf("tick %d: %d frames, want fixed 919", ticks, f)
		}
		s.tick.commitFrames()
		ticks++
	}
}

// TestPitchInvariantAcrossRates verifies the per-sample playback step scales
// inversely with the device rate, so the rendered pitch is rate-independent.
func TestPitchInvariantAcrossRates(t *testing.T) {
	steps := map[uint]float64{}
	for _, rate := range []uint{32000, 44100, 48000} {
		s := loadTestStream(t, rate, 120, 6)
		if !s.nextTick() {
			t.Fatalf("nextTick failed for rate %d", rate)
		}
		if len(s.activeChannels) == 0 {
			t.Fatalf("no active channel for rate %d", rate)
		}
		steps[rate] = s.activeChannels[0].sampleStep
	}

	base := steps[48000]
	for rate, step := range steps {
		want := base * 48000 / float64(rate)
		if math.Abs(step-want) > 1e-12 {
			t.Fatalf("rate=%d sampleStep=%v, want %v (rate*step not constant)", rate, step, want)
		}
	}
}

// TestStereoLayoutAcrossRates checks the output is always stereo 16-bit LE:
// a centered note produces non-silent data in both channels at every rate.
func TestStereoLayoutAcrossRates(t *testing.T) {
	for _, rate := range []uint{32000, 44100, 48000} {
		s := loadTestStream(t, rate, 120, 6)
		pcm := readAll(t, s)
		if len(pcm)%pcmFrameBytes != 0 {
			t.Fatalf("rate=%d: PCM length %d not a multiple of frame size %d", rate, len(pcm), pcmFrameBytes)
		}

		var leftAudible, rightAudible bool
		for i := 0; i+pcmFrameBytes <= len(pcm); i += pcmFrameBytes {
			l := int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8)
			r := int16(uint16(pcm[i+2]) | uint16(pcm[i+3])<<8)
			if l != 0 {
				leftAudible = true
			}
			if r != 0 {
				rightAudible = true
			}
			if leftAudible && rightAudible {
				break
			}
		}
		if !leftAudible || !rightAudible {
			t.Fatalf("rate=%d: audible left=%v right=%v, want both", rate, leftAudible, rightAudible)
		}
	}
}

// TestRewindResetsScheduling checks Rewind restarts the drift-free schedule
// from the first tick and reproduces the same frame count on a second pass.
func TestRewindResetsScheduling(t *testing.T) {
	s := loadTestStream(t, 32000, 120, 6)
	first := readAll(t, s)
	s.Rewind()
	second := readAll(t, s)
	if len(first) != len(second) {
		t.Fatalf("rewind changed rendered length: %d vs %d", len(first), len(second))
	}
	if s.tick.phase != 0 {
		t.Fatalf("scheduler phase after rewind = %d, want 0", s.tick.phase)
	}
}
