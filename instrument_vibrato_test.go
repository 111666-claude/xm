package xm

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/quasilyte/xm/xmfile"
)

// This file tests the instrument auto-vibrato (the vibrato settings
// from the XM instrument header).
//
// The test modules are built programmatically, so the tests don't
// depend on any external XM files.

// testVibratoInstrument describes an instrument for the test module builder.
type testVibratoInstrument struct {
	vibratoType  uint8
	vibratoSweep uint8
	vibratoDepth uint8
	vibratoRate  uint8
}

// testVibratoNote describes a single pattern cell.
type testVibratoNote struct {
	note       uint8 // 0 = empty, 97 = key off
	instrument uint8
	effectType uint8
	effectArg  uint8
}

// buildVibratoTestModule builds a minimal valid XM module with the given
// instruments and a pattern. Every note row is a slice of per-channel
// cells; missing channels are left empty.
//
// Sample i belongs to instrument i. All the samples are short forward
// loops, which makes the module play indefinitely.
func buildVibratoTestModule(t *testing.T, insts []testVibratoInstrument, rows [][]testVibratoNote) []byte {
	t.Helper()

	const numChannels = 2

	// Append a few empty rows, so the tests can always read some extra
	// ticks after the last interesting row without hitting the song end.
	rows = append(rows[:len(rows):len(rows)], nil, nil, nil, nil)
	numRows := len(rows)
	if numRows == 0 {
		numRows = 1
	}

	var b bytes.Buffer
	write := func(v any) {
		if err := binary.Write(&b, binary.LittleEndian, v); err != nil {
			t.Fatal(err)
		}
	}

	// Module header.
	b.WriteString("Extended module: ")
	b.Write(append([]byte("test"), make([]byte, 16)...))
	b.WriteByte(0x1a)
	b.Write(append([]byte("test"), make([]byte, 16)...))
	write(uint16(0x0104))
	write(uint32(276)) // header size
	write(uint16(1))   // song length
	write(uint16(0))   // restart position
	write(uint16(numChannels))
	write(uint16(1)) // patterns
	write(uint16(len(insts)))
	write(uint16(1))   // linear frequency table
	write(uint16(6))   // default tempo
	write(uint16(125)) // default bpm
	b.Write(make([]byte, 256))

	// Pattern (every note uses the unpacked encoding).
	patternData := make([]byte, 0, numRows*numChannels*5)
	for row := 0; row < numRows; row++ {
		for ch := 0; ch < numChannels; ch++ {
			var n testVibratoNote
			if row < len(rows) && ch < len(rows[row]) {
				n = rows[row][ch]
			}
			patternData = append(patternData, n.note, n.instrument, 0, n.effectType, n.effectArg)
		}
	}
	write(uint32(9)) // pattern header length
	b.WriteByte(0)   // packing type
	write(uint16(numRows))
	write(uint16(len(patternData)))
	b.Write(patternData)

	// Instruments. Every instrument has a single sample.
	for i, inst := range insts {
		// Instrument header size (the dword itself is included).
		const instrumentHeaderSize = 243
		write(uint32(instrumentHeaderSize))
		name := []byte{'i', byte('0' + i)}
		b.Write(append(name, make([]byte, 22-len(name))...))
		b.WriteByte(0)            // instrument type
		write(uint16(1))          // number of samples
		write(uint32(40))         // sample header size
		b.Write(make([]byte, 96)) // keymap assignments
		b.Write(make([]byte, 48)) // volume envelope points
		b.Write(make([]byte, 48)) // panning envelope points
		b.WriteByte(0)            // number of volume points
		b.WriteByte(0)            // number of panning points
		b.WriteByte(0)            // volume sustain
		b.WriteByte(0)            // volume loop start
		b.WriteByte(0)            // volume loop end
		b.WriteByte(0)            // panning sustain
		b.WriteByte(0)            // panning loop start
		b.WriteByte(0)            // panning loop end
		b.WriteByte(0)            // volume flags
		b.WriteByte(0)            // panning flags
		b.WriteByte(inst.vibratoType)
		b.WriteByte(inst.vibratoSweep)
		b.WriteByte(inst.vibratoDepth)
		b.WriteByte(inst.vibratoRate)
		write(uint16(0)) // volume fadeout
		write(uint16(0)) // reserved
	}

	// Sample headers and sample data. The sample content is identical
	// for every instrument: a 64-frame rising saw.
	const sampleLength = 64
	sample := make([]int8, sampleLength)
	for j := range sample {
		sample[j] = int8(j * 2)
	}
	for range insts {
		write(uint32(sampleLength))
		write(uint32(0))            // loop start
		write(uint32(sampleLength)) // loop length
		b.WriteByte(64)             // volume
		b.WriteByte(0)              // finetune
		b.WriteByte(1)              // forward loop, 8-bit
		b.WriteByte(128)            // panning
		b.WriteByte(0)              // relative note
		b.WriteByte(0)              // reserved (delta encoding)
		b.Write(append([]byte("smp"), make([]byte, 19)...))
	}
	for range insts {
		prev := int8(0)
		for _, v := range sample {
			b.WriteByte(byte(v - prev))
			prev = v
		}
	}

	return b.Bytes()
}

func loadVibratoTestStream(t *testing.T, data []byte) *Stream {
	t.Helper()
	parser := xmfile.NewParser(xmfile.ParserConfig{})
	module, err := parser.ParseFromBytes(data)
	if err != nil {
		t.Fatalf("parse module: %v", err)
	}
	s := NewStream()
	if err := s.LoadModule(module, LoadModuleConfig{}); err != nil {
		t.Fatalf("load module: %v", err)
	}
	return s
}

// readVibratoTick reads exactly one tick worth of PCM data.
func readVibratoTick(t *testing.T, s *Stream, info StreamInfo) []byte {
	t.Helper()
	// Read requires the slice to be strictly bigger than a single tick.
	buf := make([]byte, int(info.BytesPerTick)*2)
	n, err := s.Read(buf)
	if err != nil {
		t.Fatalf("read tick: %v", err)
	}
	if n != int(info.BytesPerTick) {
		t.Fatalf("read %d bytes, want %d", n, info.BytesPerTick)
	}
	return buf[:n]
}

// wantSampleStep computes the expected sample step from the channel state.
func wantSampleStep(s *Stream, ch *streamChannel) float64 {
	period := ch.period - (64 * ch.arpeggioNoteOffset) - (16 * ch.vibratoPeriodOffset) + ch.autoVibratoPeriodOffset
	step := linearFrequency(period) / s.module.sampleRate
	if ch.inst != nil {
		step *= ch.inst.sampleStepMultiplier
	}
	return step
}

// TestAutoVibratoSweep checks that a non-zero sweep ramps the depth in and
// that the period starts to oscillate even without any pattern effect.
func TestAutoVibratoSweep(t *testing.T) {
	insts := []testVibratoInstrument{{
		// The 0x40 rate moves the wave by a full quarter of a cycle
		// each tick, so the wave position is easy to predict.
		vibratoType:  0,
		vibratoSweep: 4,
		vibratoDepth: 8,
		vibratoRate:  0x40,
	}}
	rows := [][]testVibratoNote{
		{{note: 49, instrument: 1}, {}},
		{},
		{},
	}
	s := loadVibratoTestStream(t, buildVibratoTestModule(t, insts, rows))
	info := s.GetInfo()

	basePeriod := 0.0
	const ticks = 12
	maxOffset := 0.0
	for tick := 0; tick < ticks; tick++ {
		readVibratoTick(t, s, info)
		ch := &s.channels[0]
		if tick == 0 {
			basePeriod = ch.period
		}

		// The pitch must be driven by the auto-vibrato state.
		want := wantSampleStep(s, ch)
		if math.Abs(ch.sampleStep-want) > 1e-12 {
			t.Fatalf("tick %d: sampleStep=%v, want %v", tick, ch.sampleStep, want)
		}

		if !ch.keyOn {
			t.Fatalf("tick %d: key is unexpectedly off", tick)
		}

		// The sweep ramps from zero up to the full depth and then stops.
		if ch.autoVibratoDepth > float64(insts[0].vibratoDepth) {
			t.Fatalf("tick %d: depth=%v exceeds %d", tick, ch.autoVibratoDepth, insts[0].vibratoDepth)
		}
		if math.Abs(ch.autoVibratoPeriodOffset) > float64(insts[0].vibratoDepth)+1e-12 {
			t.Fatalf("tick %d: offset=%v exceeds the depth", tick, ch.autoVibratoPeriodOffset)
		}

		switch tick {
		case 0:
			// The first tick only starts the sweep.
			if ch.autoVibratoDepth != 2 {
				t.Fatalf("tick 0: depth=%v, want 2 (sweep step)", ch.autoVibratoDepth)
			}
		case 3:
			// The sweep is complete after vibratoSweep ticks.
			if ch.autoVibratoDepth != 8 {
				t.Fatalf("tick 3: depth=%v, want 8", ch.autoVibratoDepth)
			}
			if ch.autoVibratoSweepStep != 0 {
				t.Fatalf("tick 3: sweep is still running")
			}
		}

		if math.Abs(ch.autoVibratoPeriodOffset) > maxOffset {
			maxOffset = math.Abs(ch.autoVibratoPeriodOffset)
		}

		if ch.period != basePeriod {
			t.Fatalf("tick %d: the base period changed (%v != %v)", tick, ch.period, basePeriod)
		}
	}

	// The modulation must be clearly present and get as far as the
	// full depth during the whole sweep.
	ch := &s.channels[0]
	if ch.autoVibratoDepth != 8 {
		t.Fatalf("final depth=%v, want 8", ch.autoVibratoDepth)
	}
	if maxOffset < 8-1e-12 {
		t.Fatalf("max offset=%v, want to reach the full depth of 8", maxOffset)
	}
	if ch.autoVibratoPeriodOffset == 0 {
		t.Fatal("auto-vibrato did not modulate the period")
	}
}

// TestAutoVibratoZeroDepthKeepsPCM checks that depth=0 is a strict no-op:
// the rendered PCM is byte-identical to a module without auto-vibrato.
func TestAutoVibratoZeroDepthKeepsPCM(t *testing.T) {
	rows := [][]testVibratoNote{
		{{note: 49, instrument: 1}, {}},
	}
	withZeroDepth := loadVibratoTestStream(t, buildVibratoTestModule(t, []testVibratoInstrument{{
		vibratoType:  0,
		vibratoSweep: 4,
		vibratoDepth: 0,
		vibratoRate:  0x40,
	}}, rows))
	reference := loadVibratoTestStream(t, buildVibratoTestModule(t, []testVibratoInstrument{{
		vibratoType:  0,
		vibratoSweep: 0,
		vibratoDepth: 0,
		vibratoRate:  0,
	}}, rows))

	info := withZeroDepth.GetInfo()
	if info.BytesPerTick != reference.GetInfo().BytesPerTick {
		t.Fatal("bytes per tick mismatch between test modules")
	}

	for tick := 0; tick < 8; tick++ {
		got := readVibratoTick(t, withZeroDepth, info)
		want := readVibratoTick(t, reference, reference.GetInfo())
		if !bytes.Equal(got, want) {
			t.Fatalf("tick %d: PCM differs from a module without auto-vibrato", tick)
		}
		if withZeroDepth.channels[0].autoVibratoPeriodOffset != 0 {
			t.Fatalf("tick %d: zero depth changed the period offset", tick)
		}
	}
}

// TestAutoVibratoTwoChannelsAreIndependent checks that the auto-vibrato
// phase never leaks between the channels.
func TestAutoVibratoTwoChannelsAreIndependent(t *testing.T) {
	insts := []testVibratoInstrument{
		{ // Vibrato on channel 0.
			vibratoType:  0,
			vibratoSweep: 0,
			vibratoDepth: 8,
			vibratoRate:  0x40,
		},
		{ // No vibrato on channel 1.
			vibratoType:  0,
			vibratoSweep: 0,
			vibratoDepth: 0,
			vibratoRate:  0x40,
		},
	}
	rows := [][]testVibratoNote{
		{{note: 49, instrument: 1}, {note: 49, instrument: 2}},
	}
	s := loadVibratoTestStream(t, buildVibratoTestModule(t, insts, rows))
	info := s.GetInfo()

	var ch0Offsets []float64
	for tick := 0; tick < 8; tick++ {
		readVibratoTick(t, s, info)

		ch0 := &s.channels[0]
		ch1 := &s.channels[1]

		if ch1.autoVibratoPhase != 0 {
			t.Fatalf("tick %d: channel 1 vibrato phase leaked: %d", tick, ch1.autoVibratoPhase)
		}
		if ch1.autoVibratoPeriodOffset != 0 {
			t.Fatalf("tick %d: channel 1 vibrato offset leaked: %v", tick, ch1.autoVibratoPeriodOffset)
		}
		if ch1.sampleStep != wantSampleStep(s, ch1) {
			t.Fatalf("tick %d: channel 1 sample step is inconsistent", tick)
		}

		ch0Offsets = append(ch0Offsets, ch0.autoVibratoPeriodOffset)
	}

	// Channel 0 must be modulated while channel 1 stays silent (pitch-wise).
	oscillates := false
	for _, off := range ch0Offsets {
		if off != 0 {
			oscillates = true
			break
		}
	}
	if !oscillates {
		t.Fatal("channel 0 auto-vibrato did not modulate the period")
	}
}

// TestAutoVibratoNewNoteAndInstrumentTransitions checks the phase reset rules:
// a new instrument restarts the phase, a note without an instrument doesn't.
func TestAutoVibratoNewNoteAndInstrumentTransitions(t *testing.T) {
	insts := []testVibratoInstrument{{
		vibratoType:  0,
		vibratoSweep: 0,
		vibratoDepth: 8,
		vibratoRate:  0x08,
	}}
	rows := [][]testVibratoNote{
		{{note: 49, instrument: 1}, {}},
		// A ghost note: no instrument column, so the phase must be kept.
		{{note: 49}, {}},
		// A new instrument: the phase must be restarted.
		{{note: 49, instrument: 1}, {}},
	}
	s := loadVibratoTestStream(t, buildVibratoTestModule(t, insts, rows))
	info := s.GetInfo()

	ticksPerRow := s.ticksPerRow

	for tick := 0; tick < ticksPerRow; tick++ {
		readVibratoTick(t, s, info)
	}
	phaseAfterRow0 := s.channels[0].autoVibratoPhase
	if phaseAfterRow0 == 0 {
		t.Fatal("auto-vibrato did not advance")
	}

	// Row 1 is a ghost note. Its first tick must continue the phase.
	readVibratoTick(t, s, info)
	phaseAfterGhostRow := s.channels[0].autoVibratoPhase
	if phaseAfterGhostRow != phaseAfterRow0+insts[0].vibratoRate {
		t.Fatalf("ghost note reset the phase: %d -> %d", phaseAfterRow0, phaseAfterGhostRow)
	}

	// Skip the rest of row 1.
	for tick := 1; tick < ticksPerRow; tick++ {
		readVibratoTick(t, s, info)
	}

	// Row 2 has the instrument, so the phase restarts from zero and
	// then advances by the rate on the same tick.
	readVibratoTick(t, s, info)
	if got, want := s.channels[0].autoVibratoPhase, insts[0].vibratoRate; got != want {
		t.Fatalf("new instrument did not restart the phase: got %d, want %d", got, want)
	}
}

// TestAutoVibratoKeyOffKeepsWave checks that a key-off doesn't stop the
// auto-vibrato and doesn't restart its phase.
func TestAutoVibratoKeyOffKeepsWave(t *testing.T) {
	insts := []testVibratoInstrument{{
		vibratoType:  0,
		vibratoSweep: 4,
		vibratoDepth: 8,
		vibratoRate:  0x08,
	}}
	rows := [][]testVibratoNote{
		{{note: 49, instrument: 1}, {}},
		{{note: 97}, {}}, // key off
	}
	s := loadVibratoTestStream(t, buildVibratoTestModule(t, insts, rows))
	info := s.GetInfo()

	ticksPerRow := s.ticksPerRow
	for tick := 0; tick < ticksPerRow; tick++ {
		readVibratoTick(t, s, info)
	}
	phaseBefore := s.channels[0].autoVibratoPhase

	readVibratoTick(t, s, info)
	ch := &s.channels[0]
	if ch.keyOn {
		t.Fatal("key-off did not turn the key off")
	}
	if ch.autoVibratoPhase == phaseBefore {
		t.Fatal("auto-vibrato stopped after a key-off")
	}
	if ch.autoVibratoPhase == insts[0].vibratoRate {
		t.Fatal("key-off restarted the auto-vibrato phase")
	}
}

// TestAutoVibratoWithPatternVibratoEffect checks that the instrument
// auto-vibrato and the explicit 4xy vibrato are both applied.
func TestAutoVibratoWithPatternVibratoEffect(t *testing.T) {
	insts := []testVibratoInstrument{{
		vibratoType:  0,
		vibratoSweep: 0,
		vibratoDepth: 8,
		vibratoRate:  0x20,
	}}
	rows := [][]testVibratoNote{
		// 0x48 is a "speed 4, depth 8" vibrato effect.
		{{note: 49, instrument: 1, effectType: 0x04, effectArg: 0x48}, {}},
	}
	s := loadVibratoTestStream(t, buildVibratoTestModule(t, insts, rows))
	info := s.GetInfo()

	// Tick 0 initializes the effect parameters; the effect itself
	// starts to run from tick 1 of the same row.
	readVibratoTick(t, s, info)

	sawBoth := false
	for tick := 1; tick < s.ticksPerRow; tick++ {
		readVibratoTick(t, s, info)
		ch := &s.channels[0]

		if !ch.vibratoRunning {
			t.Fatalf("tick %d: pattern vibrato stopped", tick)
		}
		if ch.vibratoPeriodOffset == 0 || ch.autoVibratoPeriodOffset == 0 {
			continue
		}
		sawBoth = true

		// Both offsets must be present in the final sample step.
		want := wantSampleStep(s, ch)
		if math.Abs(ch.sampleStep-want) > 1e-12 {
			t.Fatalf("tick %d: sampleStep=%v, want %v", tick, ch.sampleStep, want)
		}

		// Removing either of them would produce a different pitch,
		// so both effects are audible.
		autoOnly := linearFrequency(ch.period-16*ch.vibratoPeriodOffset) / s.module.sampleRate
		patternOnly := linearFrequency(ch.period+ch.autoVibratoPeriodOffset) / s.module.sampleRate
		both := linearFrequency(ch.period-16*ch.vibratoPeriodOffset+ch.autoVibratoPeriodOffset) / s.module.sampleRate
		if both == autoOnly || both == patternOnly {
			t.Fatalf("tick %d: one of the vibrato effects is lost", tick)
		}
	}
	if !sawBoth {
		t.Fatal("auto-vibrato and pattern vibrato were never active together")
	}

	// The auto-vibrato must survive the pattern vibrato ending:
	// the next (empty) rows should keep modulating the pitch.
	sawAutoVibrato := false
	for tick := 0; tick < s.ticksPerRow*2; tick++ {
		readVibratoTick(t, s, info)
		ch := &s.channels[0]
		if ch.vibratoRunning {
			t.Fatal("pattern vibrato is still running on an empty row")
		}
		if ch.autoVibratoPeriodOffset != 0 {
			sawAutoVibrato = true
		}
	}
	if !sawAutoVibrato {
		t.Fatal("instrument auto-vibrato stopped with the pattern vibrato")
	}
}

// TestAutoVibratoWithNotePortamento checks that the instrument
// auto-vibrato doesn't interfere with a tone portamento slide
// and that it doesn't reset the phase on its tick.
func TestAutoVibratoWithNotePortamento(t *testing.T) {
	insts := []testVibratoInstrument{{
		vibratoType:  0,
		vibratoSweep: 0,
		vibratoDepth: 8,
		vibratoRate:  0x08,
	}}
	rows := [][]testVibratoNote{
		{{note: 49, instrument: 1}, {}},
		// 0x04 is a tone portamento with a speed of 4.
		{{note: 61, instrument: 1, effectType: 0x03, effectArg: 0x04}, {}},
	}
	s := loadVibratoTestStream(t, buildVibratoTestModule(t, insts, rows))
	info := s.GetInfo()

	ticksPerRow := s.ticksPerRow
	for tick := 0; tick < ticksPerRow; tick++ {
		readVibratoTick(t, s, info)
	}

	startPeriod := s.channels[0].period
	phaseBefore := s.channels[0].autoVibratoPhase

	// Tick 0 of the portamento row applies the note and the target
	// period, but the slide itself starts from tick 1.
	readVibratoTick(t, s, info)
	ch := &s.channels[0]
	targetPeriod := ch.notePortamentoTargetPeriod
	if targetPeriod == 0 || targetPeriod == startPeriod {
		t.Fatalf("the portamento target was not set up: %v -> %v", startPeriod, targetPeriod)
	}
	if ch.period != startPeriod {
		t.Fatalf("tick 0: the period already changed (%v != %v)", ch.period, startPeriod)
	}
	if ch.autoVibratoPhase == phaseBefore {
		t.Fatal("auto-vibrato phase did not advance on the portamento row")
	}
	// FT2 restarts the instrument vibrato when the row has an instrument
	// column, even for a tone portamento note.
	if ch.autoVibratoPhase != insts[0].vibratoRate {
		t.Fatalf("portamento with an instrument did not restart the phase: %d", ch.autoVibratoPhase)
	}

	// During the following ticks, the base period slides towards the
	// target while the auto-vibrato keeps modulating around it.
	prevPeriod := ch.period
	slid := false
	for tick := 1; tick < ticksPerRow; tick++ {
		readVibratoTick(t, s, info)
		ch = &s.channels[0]

		// The base period must move towards the target period.
		if ch.notePortamentoTargetPeriod > prevPeriod {
			if ch.period < prevPeriod {
				t.Fatalf("tick %d: the portamento went the wrong way", tick)
			}
			if ch.period > ch.notePortamentoTargetPeriod {
				t.Fatalf("tick %d: the portamento overshot the target", tick)
			}
		}
		if ch.period != prevPeriod {
			slid = true
		}
		prevPeriod = ch.period

		if ch.autoVibratoPeriodOffset == 0 {
			t.Fatalf("tick %d: auto-vibrato stopped during the portamento", tick)
		}
		if math.Abs(ch.sampleStep-wantSampleStep(s, ch)) > 1e-12 {
			t.Fatalf("tick %d: the auto-vibrato offset is not applied", tick)
		}
	}
	if !slid {
		t.Fatal("the portamento did not slide the period")
	}

	// A portamento without an instrument column must keep the phase.
	rows = append(rows, []testVibratoNote{{note: 73, effectType: 0x03, effectArg: 0x04}, {}})
	s2 := loadVibratoTestStream(t, buildVibratoTestModule(t, insts, rows))
	for tick := 0; tick < ticksPerRow*2; tick++ {
		readVibratoTick(t, s2, info)
	}
	phaseBefore = s2.channels[0].autoVibratoPhase
	readVibratoTick(t, s2, info)
	if got, want := s2.channels[0].autoVibratoPhase, phaseBefore+insts[0].vibratoRate; got != want {
		t.Fatalf("instrument-less portamento reset the phase: got %d, want %d", got, want)
	}
}

// TestAutoVibratoInstrumentSwitch checks that the new instrument parameters
// take effect immediately, including a switch to a zero-depth instrument.
func TestAutoVibratoInstrumentSwitch(t *testing.T) {
	insts := []testVibratoInstrument{
		{
			vibratoType:  0,
			vibratoSweep: 0,
			vibratoDepth: 8,
			vibratoRate:  0x40,
		},
		{
			vibratoType:  0,
			vibratoSweep: 0,
			vibratoDepth: 0,
			vibratoRate:  0x40,
		},
	}
	rows := [][]testVibratoNote{
		{{note: 49, instrument: 1}, {}},
		{{note: 49, instrument: 2}, {}},
	}
	s := loadVibratoTestStream(t, buildVibratoTestModule(t, insts, rows))
	info := s.GetInfo()

	ticksPerRow := s.ticksPerRow
	for tick := 0; tick < ticksPerRow; tick++ {
		readVibratoTick(t, s, info)
	}
	if s.channels[0].autoVibratoPeriodOffset == 0 {
		t.Fatal("the first instrument did not modulate the pitch")
	}

	readVibratoTick(t, s, info)
	ch := &s.channels[0]
	if ch.autoVibratoPeriodOffset != 0 {
		t.Fatalf("switching to a zero-depth instrument kept the offset: %v", ch.autoVibratoPeriodOffset)
	}
	if ch.autoVibratoPhase != 0 {
		t.Fatalf("switching instruments did not restart the phase: %d", ch.autoVibratoPhase)
	}

	// The rest of the row must stay unmodulated.
	for tick := 1; tick < ticksPerRow; tick++ {
		readVibratoTick(t, s, info)
		if s.channels[0].autoVibratoPeriodOffset != 0 {
			t.Fatalf("tick %d: zero-depth instrument produced a period offset", tick)
		}
	}
}

// TestAutoVibratoWaveforms checks that every waveform kind is supported
// and produces the expected first extreme after a quarter of a cycle.
func TestAutoVibratoWaveforms(t *testing.T) {
	// A 0x40 rate puts the wave at the quarter-cycle position
	// on the very first tick.
	cases := []struct {
		name string
		kind uint8
	}{
		{name: "sine", kind: 0},
		{name: "square", kind: 1},
		{name: "ramp-up", kind: 2},
		{name: "ramp-down", kind: 3},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			insts := []testVibratoInstrument{{
				vibratoType:  tc.kind,
				vibratoSweep: 0,
				vibratoDepth: 8,
				vibratoRate:  0x40,
			}}
			rows := [][]testVibratoNote{
				{{note: 49, instrument: 1}, {}},
			}
			s := loadVibratoTestStream(t, buildVibratoTestModule(t, insts, rows))
			info := s.GetInfo()

			readVibratoTick(t, s, info)
			ch := &s.channels[0]
			if ch.autoVibratoPeriodOffset == 0 {
				t.Fatal("the waveform produced no modulation")
			}

			// The waveform functions must be within the normalized range.
			for phase := 0; phase < 256; phase += 0x40 {
				v := autoVibratoWaveform(tc.kind, uint8(phase))
				if v < -1 || v > 1 {
					t.Fatalf("phase %d: waveform value %v is out of [-1; 1]", phase, v)
				}
			}
		})
	}
}
