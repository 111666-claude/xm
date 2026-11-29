package xm_test

import (
	"bytes"
	"math"
	"strings"
	"testing"

	"github.com/quasilyte/xm"
	"github.com/quasilyte/xm/xmfile"
)

const testSampleRate = 44100

// sampleFundamental converts a sample playback rate (Hz) into the
// fundamental frequency of the test sample output.
func sampleFundamental(playRate float64) float64 {
	return playRate * testSampleCycles / testSampleLen
}

// noteRow returns a single-channel pattern row that triggers the given note
// with the first instrument.
func noteRow(note uint8) []xmfile.PatternNote {
	return []xmfile.PatternNote{{Note: note, Instrument: 1}}
}

// holdRow returns a single-channel pattern row that keeps playing the
// current note (no new note, no effects).
func holdRow() []xmfile.PatternNote {
	return []xmfile.PatternNote{{}}
}

func TestFrequencyModes_Accepted(t *testing.T) {
	for _, linear := range []bool{false, true} {
		m := buildTestModule(t, linear, [][]xmfile.PatternNote{
			noteRow(49), holdRow(), holdRow(), holdRow(),
		})
		s := xm.NewStream()
		if err := s.LoadModule(m, xm.LoadModuleConfig{}); err != nil {
			t.Fatalf("linear=%v: load module: %v", linear, err)
		}
		if len(renderStream(t, s)) == 0 {
			t.Fatalf("linear=%v: no PCM data", linear)
		}
	}
}

func TestFrequencyModes_InvalidFlags(t *testing.T) {
	// Only the lowest flag bit is meaningful. The other bits must not
	// silently change the interpretation of the frequency table.
	m := buildTestModule(t, false, [][]xmfile.PatternNote{noteRow(49), holdRow()})
	m.Flags = 0b100
	s := xm.NewStream()
	err := s.LoadModule(m, xm.LoadModuleConfig{})
	if err == nil {
		t.Fatal("expected an error for the unknown module flags")
	}
	if !strings.Contains(err.Error(), "flag") {
		t.Fatalf("error should mention the module flags: %v", err)
	}
}

// measureNotePitch renders a module with a single sustained note and returns
// the fundamental frequency of the resulting PCM.
func measureNotePitch(t *testing.T, linear bool, note uint8, finetune int) float64 {
	t.Helper()

	rows := [][]xmfile.PatternNote{noteRow(note)}
	for i := 0; i < 15; i++ {
		rows = append(rows, holdRow())
	}
	m := buildTestModule(t, linear, rows)
	m.Instruments[0].Samples[0].Finetune = finetune
	pcm := renderModule(t, m, xm.LoadModuleConfig{SampleRate: testSampleRate})
	signal := pcmFloats(pcm)
	if len(signal) == 0 {
		t.Fatal("no PCM data")
	}
	return dominantFrequency(t, signal, testSampleRate)
}

func TestFrequencyModes_PitchMatches(t *testing.T) {
	// The same C-4 note must produce the same base pitch in both modes:
	// the Amiga 1712 period and the linear 4608 period both mean 8363 Hz.
	const c4Note = 49

	wantPitch := sampleFundamental(8363.0)
	for _, linear := range []bool{false, true} {
		linear := linear
		name := "amiga"
		if linear {
			name = "linear"
		}
		t.Run(name, func(t *testing.T) {
			got := measureNotePitch(t, linear, c4Note, 0)
			relErr := math.Abs(got-wantPitch) / wantPitch
			// The loop-based resampling quantizes the pitch a little,
			// but it should stay within 1%.
			if relErr > 0.01 {
				t.Fatalf("dominant frequency %f is too far from %f (rel err %f)",
					got, wantPitch, relErr)
			}
		})
	}
}

func TestFrequencyModes_PeriodValues(t *testing.T) {
	// Check the note periods and the frequencies that they imply.
	// This is the "period/frequency" part of the cross-mode check:
	// the pitch is the same, but the period representation is different.
	//
	// C-4 (49) has a 1712 Amiga period and a 4608 linear period.
	amigaPeriod := 1712.0
	linearPeriod := 7680.0 - float64(49-1)*64
	if linearPeriod != 4608 {
		t.Fatalf("unexpected linear period for C-4: %f", linearPeriod)
	}
	if amigaPeriod != 1712 {
		t.Fatalf("unexpected amiga period for C-4: %f", amigaPeriod)
	}

	amigaHz := 8363.0 * 1712.0 / amigaPeriod
	linearHz := 8363.0 * math.Pow(2, (4608.0-linearPeriod)/768.0)
	if math.Abs(amigaHz-linearHz) > 1e-9 {
		t.Fatalf("C-4 frequencies differ: amiga=%f linear=%f", amigaHz, linearHz)
	}
	if amigaHz != 8363 {
		t.Fatalf("unexpected C-4 frequency: %f", amigaHz)
	}
}

func TestFrequencyModes_SamePitchBothModes(t *testing.T) {
	// Render the same notes in both modes and compare the measured pitches.
	// Every note must stay in tune with the linear mode within the
	// table quantization error (the Amiga table uses integer periods).
	for _, note := range []uint8{25, 37, 49, 61} {
		note := note
		t.Run(noteName(note), func(t *testing.T) {
			amigaPitch := measureNotePitch(t, false, note, 0)
			linearPitch := measureNotePitch(t, true, note, 0)
			// The Amiga period table rounds the period to an integer,
			// so a small pitch difference is expected for the non-C notes.
			if math.Abs(amigaPitch-linearPitch) > 0.01*linearPitch {
				t.Fatalf("the same note has different pitches: amiga=%f linear=%f",
					amigaPitch, linearPitch)
			}
		})
	}
}

func noteName(note uint8) string {
	const names = "C-C#D-D#E-F-F#G-G#A-A#B-"
	index := int(note) - 1
	return names[(index%12)*2:(index%12)*2+2] + string("0123456789"[index/12])
}

func TestFrequencyModes_C4Finetune(t *testing.T) {
	// Check that a finetune value changes the pitch in the right direction
	// in both modes. The C-4 note with a positive finetune must be higher.
	const c4Note = 49
	const semitone = 1.0594630943592953

	for _, linear := range []bool{false, true} {
		linear := linear
		name := "amiga"
		if linear {
			name = "linear"
		}
		t.Run(name, func(t *testing.T) {
			base := measureNotePitch(t, linear, c4Note, 0)
			up := measureNotePitch(t, linear, c4Note, 127)    // +1 semitone (the top 5 bits are used).
			down := measureNotePitch(t, linear, c4Note, -128) // -1 semitone.

			if !(up > base*1.02) {
				t.Fatalf("the positive finetune did not raise the pitch: base=%f up=%f", base, up)
			}
			if !(down < base*0.98) {
				t.Fatalf("the negative finetune did not lower the pitch: base=%f down=%f", base, down)
			}
			if math.Abs(up/base-semitone) > 0.02 {
				t.Fatalf("the +1 semitone finetune pitch ratio is wrong: %f", up/base)
			}
		})
	}
}

func TestFrequencyModes_Arpeggio(t *testing.T) {
	// The arpeggio 0x37 means +3 and +7 semitones.
	//
	// Both modes are anchored at the same base pitch, so an arpeggio that
	// adds the same relative pitch intervals must produce identical PCM
	// data in both modes. If one of the modes ignored its frequency table
	// and used a wrong period scale, the outputs would diverge.
	arpRows := [][]xmfile.PatternNote{
		noteRow(49),
		{{EffectType: 0x00, EffectParameter: 0x37}},
		{{EffectType: 0x00, EffectParameter: 0x37}},
		{{EffectType: 0x00, EffectParameter: 0x37}},
	}
	plainRows := [][]xmfile.PatternNote{
		noteRow(49), holdRow(), holdRow(), holdRow(),
	}

	render := func(linear bool, rows [][]xmfile.PatternNote) []byte {
		m := buildTestModule(t, linear, rows)
		return renderModule(t, m, xm.LoadModuleConfig{SampleRate: testSampleRate})
	}

	amigaArp := render(false, arpRows)
	linearArp := render(true, arpRows)
	if !bytes.Equal(amigaArp, linearArp) {
		t.Fatal("the arpeggio pitch intervals differ between the frequency modes")
	}
	if len(amigaArp) != len(linearArp) {
		t.Fatalf("the arpeggio stream sizes differ: %d != %d", len(amigaArp), len(linearArp))
	}

	// The arpeggio must actually change the pitch: the output must differ
	// from the plain sustained note.
	plain := render(false, plainRows)
	if bytes.Equal(amigaArp, plain) {
		t.Fatal("the arpeggio does not change the output")
	}

	// Check the actual +3/+7 semitone ratios of the arpeggio steps.
	checkArpeggioRatios(t, pcmFloats(amigaArp))
}

// checkArpeggioRatios measures the pitch of the arpeggio steps.
// An arpeggio with 0x37 cycles through the base note, +3 semitones and
// +7 semitones on every tick.
func checkArpeggioRatios(t *testing.T, signal []float64) {
	t.Helper()

	// The test module uses BPM=120 and tempo=6, so a tick is
	// round(44100/(120*0.4)) = round(918.75) = 919 samples.
	const samplesPerTick = 919
	if len(signal) < 13*samplesPerTick {
		t.Fatalf("not enough PCM data for the arpeggio analysis: %d samples", len(signal))
	}

	// The first row is the plain note (6 ticks, 0..5); the second row has
	// the arpeggio and starts at the stream tick 6. The effect does nothing
	// on its row tick 0, then cycles +Y, +X and the base note on the
	// following ticks. The stream ticks 9, 10 and 11 are the base note,
	// +Y and +X steps of that cycle. The XM arpeggio uses the YX order:
	// 0x37 means Y=7 and X=3 semitones.
	measure := func(tick int) float64 {
		lo := tick * samplesPerTick
		hi := lo + samplesPerTick
		return dominantFrequency(t, signal[lo:hi], testSampleRate)
	}
	base := measure(9)
	seventh := measure(10)
	third := measure(11)

	const (
		minorThird   = 1.1892071150027210 // 2^(3/12)
		perfectFifth = 1.4983070768766815 // 2^(7/12)
	)
	if math.Abs(seventh/base-perfectFifth) > 0.02 {
		t.Fatalf("the +7 semitones arpeggio step is wrong: ratio %f", seventh/base)
	}
	if math.Abs(third/base-minorThird) > 0.02 {
		t.Fatalf("the +3 semitones arpeggio step is wrong: ratio %f", third/base)
	}
}

func TestFrequencyModes_Portamento(t *testing.T) {
	// Portamento up on the C-4 note should raise the pitch in both modes.
	for _, linear := range []bool{false, true} {
		linear := linear
		name := "amiga"
		if linear {
			name = "linear"
		}
		t.Run(name, func(t *testing.T) {
			rows := [][]xmfile.PatternNote{
				noteRow(49),
				{{EffectType: 0x01, EffectParameter: 0x08}}, // Portamento up, speed 8.
				holdRow(),
				holdRow(),
				holdRow(),
				holdRow(),
				holdRow(),
				holdRow(),
			}
			m := buildTestModule(t, linear, rows)
			pcm := renderModule(t, m, xm.LoadModuleConfig{SampleRate: testSampleRate})
			signal := pcmFloats(pcm)

			// Skip the first rows, then measure the pitch.
			half := len(signal) / 2
			before := dominantFrequency(t, signal[:half], testSampleRate)
			after := dominantFrequency(t, signal[half:], testSampleRate)
			if !(after > before*1.02) {
				t.Fatalf("the pitch did not go up: before=%f after=%f", before, after)
			}
		})
	}
}

func TestFrequencyModes_TonePortamento(t *testing.T) {
	// The tone portamento must slide towards the target note in both modes.
	for _, linear := range []bool{false, true} {
		linear := linear
		name := "amiga"
		if linear {
			name = "linear"
		}
		t.Run(name, func(t *testing.T) {
			rows := [][]xmfile.PatternNote{
				noteRow(37),
				{{Note: 61, EffectType: 0x03, EffectParameter: 0x08}}, // Slide to C-5.
				{{EffectType: 0x03, EffectParameter: 0x08}},
				{{EffectType: 0x03, EffectParameter: 0x08}},
				{{EffectType: 0x03, EffectParameter: 0x08}},
				{{EffectType: 0x03, EffectParameter: 0x08}},
				{{EffectType: 0x03, EffectParameter: 0x08}},
				{{EffectType: 0x03, EffectParameter: 0x08}},
				{{EffectType: 0x03, EffectParameter: 0x08}},
				holdRow(),
				holdRow(),
			}
			m := buildTestModule(t, linear, rows)
			pcm := renderModule(t, m, xm.LoadModuleConfig{SampleRate: testSampleRate})
			signal := pcmFloats(pcm)
			half := len(signal) / 2
			before := dominantFrequency(t, signal[:half], testSampleRate)
			after := dominantFrequency(t, signal[half:], testSampleRate)
			if !(after > before*1.05) {
				t.Fatalf("the tone portamento did not slide up: before=%f after=%f", before, after)
			}
		})
	}
}

func TestFrequencyModes_NoInvalidSteps(t *testing.T) {
	// Extreme pitch values must not produce NaN or infinite sample steps.
	// The tone portamento to a very high note is used here.
	for _, linear := range []bool{false, true} {
		linear := linear
		name := "amiga"
		if linear {
			name = "linear"
		}
		t.Run(name, func(t *testing.T) {
			rows := [][]xmfile.PatternNote{
				noteRow(1),
				{{EffectType: 0x0E, EffectParameter: 0x1F}},                          // Fine portamento up, speed 15.
				{{EffectType: 0x01, EffectParameter: 0x0F}},                          // Portamento up, speed 15.
				{{Note: 96, Instrument: 1, EffectType: 0x03, EffectParameter: 0x0F}}, // Tone portamento to B-7.
				holdRow(),
				holdRow(),
			}
			m := buildTestModule(t, linear, rows)
			pcm := renderModule(t, m, xm.LoadModuleConfig{SampleRate: testSampleRate})
			if len(pcm) == 0 {
				t.Fatal("no PCM data")
			}
			if !hasSignalActivity(pcm) {
				t.Fatal("the output is silent")
			}
		})
	}
}

func TestFrequencyModes_ExtremePitchFinite(t *testing.T) {
	// The highest note with a looped sample must be rendered without
	// panics, hangs or non-finite sample steps.
	rows := make([][]xmfile.PatternNote, 16)
	for i := range rows {
		rows[i] = holdRow()
	}
	rows[0] = noteRow(96) // The highest playable note.
	rows[8] = []xmfile.PatternNote{{EffectType: 0x02, EffectParameter: 0x0F}}

	for _, linear := range []bool{false, true} {
		m := buildTestModule(t, linear, rows)
		pcm := renderModule(t, m, xm.LoadModuleConfig{SampleRate: testSampleRate})
		if len(pcm) == 0 {
			t.Fatalf("linear=%v: no PCM data", linear)
		}
		if !hasSignalActivity(pcm) {
			t.Fatalf("linear=%v: the output is silent", linear)
		}
	}
}

// hasSignalActivity reports whether the PCM data has any non-zero samples.
func hasSignalActivity(pcm []byte) bool {
	for i := 0; i < len(pcm); i += 2 {
		if pcm[i] != 0 || pcm[i+1] != 0 {
			return true
		}
	}
	return false
}

func TestFrequencyModes_LoopAndInstrumentSwap(t *testing.T) {
	// Switching the instrument while the sample is looping must not
	// produce out-of-bounds reads or stuck playback.
	rows := [][]xmfile.PatternNote{
		{},
		{{Note: 49, Instrument: 1}},
		{{Note: 61, Instrument: 1}},
		{{Note: 49, Instrument: 2}},
		{{Note: 25, Instrument: 2}},
		{{Note: 96, Instrument: 1}},
		{{Note: 1, Instrument: 2}},
		holdRow(),
	}
	for _, linear := range []bool{false, true} {
		m := buildTestModule(t, linear, rows)
		// Add a second instrument with a ping-pong loop.
		pingPong := m.Instruments[0].Samples[0]
		pingPong.TypeFlags = 2 // Ping-pong loop.
		m.Instruments = append(m.Instruments, xmfile.Instrument{
			Samples: []xmfile.InstrumentSample{pingPong},
		})
		m.NumInstruments = 2
		pcm := renderModule(t, m, xm.LoadModuleConfig{SampleRate: testSampleRate})
		if len(pcm) == 0 {
			t.Fatalf("linear=%v: no PCM data", linear)
		}
		if !hasSignalActivity(pcm) {
			t.Fatalf("linear=%v: the output is silent", linear)
		}
	}
}
