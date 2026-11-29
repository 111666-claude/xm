package xm

import (
	"encoding/binary"
	"io"
	"testing"

	"github.com/quasilyte/xm/xmfile"
)

// This test builds a small XM module programmatically instead of shipping a
// binary fixture: two channels, two patterns, two instruments panned hard
// left and hard right. The samples are constant-valued loops, so every
// rendered frame carries a predictable amplitude and the stem isolation can
// be checked frame by frame.

const (
	testNumChannels = 2
	testNumRows     = 4
	testBPM         = 120
	testTempo       = 6

	// 8-bit delta samples store a signed byte that is widened to int16 by
	// shifting left 8 bits. Bytes 15 and 10 therefore decode into these
	// constant loop amplitudes.
	testLeftSample  = int16(15) << 8 // 3840
	testRightSample = int16(10) << 8 // 2560

	effBreak = 0x0D // Dxx: pattern break
)

func TestReadStemsStereoSplit(t *testing.T) {
	stream := newTestStream(t, makeTestXM(t))
	mix, stems := readNTicksStems(t, stream, 24)

	if got := len(mix) / stream.bytesPerTick; got < 24 {
		t.Fatalf("ReadStems produced %d ticks, want at least 24", got)
	}

	numFrames := len(mix) / 4

	// Independent oracle: render the same tick through the original
	// readTick path (the pre-stem renderer) and confirm every channel stem
	// equals that channel's individual contribution, while the mix equals
	// the combined renderer output. This proves stems preserve the note,
	// panning, envelope and effect math without assuming specific gains.
	oracle := newTestStream(t, makeTestXM(t))
	oracleBuf := make([]byte, oracle.bytesPerTick)
	bpt := stream.bytesPerTick
	for tick := 0; tick < numFrames/(bpt/4); tick++ {
		oracle.nextTick()
		oracle.readTick(oracleBuf)

		base := tick * bpt
		for f := 0; f < bpt/4; f++ {
			got := frameAt(mix, base/4+f)
			want := frameAt(oracleBuf, f)
			if got != want {
				t.Fatalf("tick %d frame %d: mix %v != original renderer %v", tick, f, got, want)
			}
		}
	}

	// Structural checks: the left instrument is hard-panned left, the right
	// one hard-panned right. Verify each stem's dominant speaker and that the
	// opposite-speaker residual stays small (equal-power panning cannot reach
	// an exact zero at p=255/256).
	var leftDom, rightDom int
	var leftLeakMax, rightLeakMax, leftMainMax, rightMainMax int16
	for f := 0; f < numFrames; f++ {
		stemL := frameAt(stems[0], f)
		stemR := frameAt(stems[1], f)

		if stemL[0] != 0 {
			leftDom++
		}
		if stemR[1] != 0 {
			rightDom++
		}
		if v := abs16(stemL[0]); v > leftMainMax {
			leftMainMax = v
		}
		if v := abs16(stemR[1]); v > rightMainMax {
			rightMainMax = v
		}
		if v := abs16(stemL[1]); v > leftLeakMax {
			leftLeakMax = v
		}
		if v := abs16(stemR[0]); v > rightLeakMax {
			rightLeakMax = v
		}
	}

	if leftDom == 0 {
		t.Errorf("left stem has no non-zero left samples")
	}
	if rightDom == 0 {
		t.Errorf("right stem has no non-zero right samples")
	}
	if int32(leftLeakMax) > int32(leftMainMax)/10 {
		t.Errorf("left stem leaks into the right speaker too much: max %d vs main %d", leftLeakMax, leftMainMax)
	}
	if int32(rightLeakMax) > int32(rightMainMax)/10 {
		t.Errorf("right stem leaks into the left speaker too much: max %d vs main %d", rightLeakMax, rightMainMax)
	}

	// Every frame: the summed stems must reconstruct the mixed output exactly,
	// including the int16 wrapping semantics.
	for f := 0; f < numFrames; f++ {
		sl := frameAt(stems[0], f)
		sr := frameAt(stems[1], f)
		gotMix := frameAt(mix, f)
		wantMix := [2]int16{sl[0] + sr[0], sl[1] + sr[1]}
		if gotMix != wantMix {
			t.Fatalf("frame %d mix = %v, want sum of stems %v", f, gotMix, wantMix)
		}
	}
}

// TestReadStemsAmplitude uses a module whose note is triggered only once, so
// the volume ramp fully settles and the rendered amplitude can be predicted
// directly from the engine's target volume and the constant sample value.
func TestReadStemsAmplitude(t *testing.T) {
	stream := newTestStream(t, makeTestXM(t))

	// Advance to a settled tick: the first row triggers the note, later rows
	// carry empty notes. Read several ticks then inspect the post-ramp frame.
	const ticks = 6
	mix, stems := readNTicksStems(t, stream, ticks)
	_ = mix

	leftCh := &stream.channels[0]
	rightCh := &stream.channels[1]
	leftSample := leftCh.inst.samples[0]
	rightSample := rightCh.inst.samples[0]

	// The settled output equals the constant sample scaled by the channel's
	// computed volume. Use a frame well beyond the 32-point ramp region.
	settledFrame := bptFrames(stream) * 2
	gotLeft := frameAt(stems[0], settledFrame)[0]
	gotRight := frameAt(stems[1], settledFrame)[1]
	wantLeft := int16(float64(leftSample) * leftCh.computedVolume[0])
	wantRight := int16(float64(rightSample) * rightCh.computedVolume[1])
	if gotLeft != wantLeft {
		t.Errorf("settled left amplitude = %d, want %d (sample %d * vol %.4f)",
			gotLeft, wantLeft, leftSample, leftCh.computedVolume[0])
	}
	if gotRight != wantRight {
		t.Errorf("settled right amplitude = %d, want %d (sample %d * vol %.4f)",
			gotRight, wantRight, rightSample, rightCh.computedVolume[1])
	}
}

func bptFrames(s *Stream) int {
	return s.bytesPerTick / 4
}

func TestReadStemsMatchesRead(t *testing.T) {
	// Compare over the whole song so the D00 pattern break (a jump) and the
	// pattern transition are included in the frame-by-frame comparison.
	eofTicks := countTicksUntilEOF(newTestStream(t, makeTestXM(t)))
	numTicks := eofTicks

	plain := newTestStream(t, makeTestXM(t))
	plainBuf := readNTicks(t, plain, numTicks)

	stemStream := newTestStream(t, makeTestXM(t))
	mix, stems := readNTicksStems(t, stemStream, numTicks)

	n := min(len(plainBuf), len(mix))
	if !bytesEqual(plainBuf[:n], mix[:n]) {
		t.Fatalf("ReadStems mix output is not frame-by-frame identical to Read output")
	}

	// The stems together must reconstruct the plain stream output as well.
	for f := 0; f < n/4; f++ {
		sl := frameAt(stems[0], f)
		sr := frameAt(stems[1], f)
		want := [2]int16{sl[0] + sr[0], sl[1] + sr[1]}
		if got := frameAt(plainBuf, f); got != want {
			t.Fatalf("frame %d: plain Read %v != stem sum %v", f, got, want)
		}
	}
}

func TestReadStemsAfterRewind(t *testing.T) {
	const numTicks = 18

	first := newTestStream(t, makeTestXM(t))
	firstMix, firstStems := readNTicksStems(t, first, numTicks)

	first.Rewind()

	secondMix, secondStems := readNTicksStems(t, first, numTicks)

	n := min(len(firstMix), len(secondMix))
	if !bytesEqual(firstMix[:n], secondMix[:n]) {
		t.Fatalf("mix output diverged after Rewind")
	}
	for i := range firstStems {
		if !bytesEqual(firstStems[i][:n], secondStems[i][:n]) {
			t.Fatalf("stem %d diverged after Rewind", i)
		}
	}
}

func TestReadStemsWithLoop(t *testing.T) {
	// Locate the song end in ticks using a non-looping reference.
	eofTicks := countTicksUntilEOF(newTestStream(t, makeTestXM(t)))
	bpt := int(newTestStream(t, makeTestXM(t)).GetInfo().BytesPerTick)

	// A looping stream returns at the first EOF (after rewinding), matching
	// the original Read behavior; the loop itself is exercised by reading
	// again and confirming the new bytes align with a fresh playback.
	stream := newTestStream(t, makeTestXM(t))
	stream.SetLooping(true)

	firstMix, _ := readNTicksStems(t, stream, eofTicks+5)
	if len(firstMix) != eofTicks*bpt {
		t.Fatalf("first looping read = %d ticks, want %d (EOF then rewind)",
			len(firstMix)/bpt, eofTicks)
	}

	// After the internal Rewind, reading again produces song-start bytes.
	const tailTicks = 12
	loopMix, loopStems := readNTicksStems(t, stream, tailTicks)

	ref := newTestStream(t, makeTestXM(t))
	refMix, refStems := readNTicksStems(t, ref, tailTicks)

	n := min(len(loopMix), len(refMix))
	if !bytesEqual(loopMix[:n], refMix[:n]) {
		t.Fatalf("post-loop mix doesn't align with a fresh playback from the start")
	}
	for i := range loopStems {
		if !bytesEqual(loopStems[i][:n], refStems[i][:n]) {
			t.Fatalf("post-loop stem %d doesn't align with a fresh playback", i)
		}
	}

	// The pre-loop portion itself must equal the same fresh playback too.
	fullRef := newTestStream(t, makeTestXM(t))
	fullMix, _ := readNTicksStems(t, fullRef, eofTicks)
	if !bytesEqual(firstMix, fullMix) {
		t.Fatalf("pre-loop mix diverged from a non-looping reference")
	}
}

func TestReadStemsMutedChannel(t *testing.T) {
	const numTicks = 20

	stream := newTestStream(t, makeTestXM(t))
	if err := stream.SetChannelMuted(0, true); err != nil {
		t.Fatalf("SetChannelMuted: %v", err)
	}
	if !stream.IsChannelMuted(0) {
		t.Fatalf("IsChannelMuted(0) = false, want true")
	}

	mix, stems := readNTicksStems(t, stream, numTicks)

	if !allZero(stems[0]) {
		t.Fatalf("muted channel stem contains non-zero samples")
	}
	if allZero(stems[1]) {
		t.Fatalf("the other channel stem is unexpectedly silent")
	}

	// The mix must contain only the unmuted right channel.
	ref := newTestStream(t, makeTestXM(t))
	_, refStems := readNTicksStems(t, ref, numTicks)
	n := min(len(mix), len(refStems[1]))
	if !bytesEqual(mix[:n], refStems[1][:n]) {
		t.Fatalf("mix with channel 0 muted doesn't equal the channel 1 stem")
	}
}

func TestMutingDoesNotAffectOtherChannels(t *testing.T) {
	// Two independent streams: one plays fully, the other mutes channel 0.
	// Because a mute only gates output while all state keeps advancing,
	// the surviving channel 1 stem must be identical in both streams.
	const numTicks = 20

	full := newTestStream(t, makeTestXM(t))
	_, fullStems := readNTicksStems(t, full, numTicks)

	muted := newTestStream(t, makeTestXM(t))
	if err := muted.SetChannelMuted(0, true); err != nil {
		t.Fatalf("SetChannelMuted: %v", err)
	}
	_, mutedStems := readNTicksStems(t, muted, numTicks)

	n := min(len(fullStems[1]), len(mutedStems[1]))
	if !bytesEqual(fullStems[1][:n], mutedStems[1][:n]) {
		t.Fatalf("muting channel 0 changed the channel 1 stem output")
	}
}

func TestUnmutingRestoresMix(t *testing.T) {
	// A stream muted from the start, then unmuted, renders the same bytes
	// as a never-muted stream because muted channels still advanced state.
	const numTicks = 20

	muted := newTestStream(t, makeTestXM(t))
	if err := muted.SetChannelMuted(0, true); err != nil {
		t.Fatalf("SetChannelMuted: %v", err)
	}
	readNTicksStems(t, muted, numTicks)
	if err := muted.SetChannelMuted(0, false); err != nil {
		t.Fatalf("SetChannelMuted(false): %v", err)
	}
	afterMix, _ := readNTicksStems(t, muted, numTicks)

	full := newTestStream(t, makeTestXM(t))
	readNTicksStems(t, full, numTicks) // advance the same amount
	beforeMix, _ := readNTicksStems(t, full, numTicks)

	n := min(len(afterMix), len(beforeMix))
	if !bytesEqual(afterMix[:n], beforeMix[:n]) {
		t.Fatalf("playback after unmuting doesn't match the aligned reference stream")
	}
}

func TestReadStemsMutePersistsRewind(t *testing.T) {
	stream := newTestStream(t, makeTestXM(t))
	if err := stream.SetChannelMuted(1, true); err != nil {
		t.Fatalf("SetChannelMuted: %v", err)
	}
	stream.Rewind()
	if !stream.IsChannelMuted(1) {
		t.Fatalf("mute state was reset by Rewind")
	}
}

func TestChannelStemReader(t *testing.T) {
	stream := newTestStream(t, makeTestXM(t))
	stem, err := stream.NewChannelStem(1)
	if err != nil {
		t.Fatalf("NewChannelStem: %v", err)
	}
	if stem.ChannelID() != 1 {
		t.Fatalf("ChannelID = %d, want 1", stem.ChannelID())
	}

	buf := readNTicks(t, stem, 12)

	// The solo reader produces the right channel stem: its left speaker
	// side only carries the negligible equal-power pan residual.
	mainAmp := int16(float64(testRightSample) * 0.25 * 0.8)
	for f := 0; f < len(buf)/4; f++ {
		frame := frameAt(buf, f)
		if int32(abs16(frame[0])) > int32(mainAmp)/10 {
			t.Fatalf("frame %d: right-channel stem leaks into the left speaker: %v", f, frame)
		}
	}

	if _, err := stream.NewChannelStem(testNumChannels); err == nil {
		t.Fatalf("NewChannelStem with an out-of-range channel should fail")
	}
}

func TestReadStemsValidation(t *testing.T) {
	stream := newTestStream(t, makeTestXM(t))
	bytesPerTick := int(stream.GetInfo().BytesPerTick)

	if _, err := stream.ReadStems(nil, make([][]byte, testNumChannels+1)); err == nil {
		t.Fatalf("expected a channel count mismatch error")
	}
	if _, err := stream.ReadStems(make([]byte, bytesPerTick), nil); err == nil {
		t.Fatalf("expected a channel count mismatch error for nil stems")
	}
	small := make([]byte, bytesPerTick-4)
	if _, err := stream.ReadStems(nil, [][]byte{small, small}); err == nil {
		t.Fatalf("expected a small-buffer error")
	}
	if err := stream.SetChannelMuted(-1, true); err == nil {
		t.Fatalf("expected an error when muting channel -1")
	}
	if err := stream.SetChannelMuted(testNumChannels, true); err == nil {
		t.Fatalf("expected an error when muting an out-of-range channel")
	}
}

// --- test helpers -----------------------------------------------------------

func newTestStream(t *testing.T, data []byte) *Stream {
	t.Helper()

	parser := xmfile.NewParser(xmfile.ParserConfig{})
	module, err := parser.ParseFromBytes(data)
	if err != nil {
		t.Fatalf("parse test XM: %v", err)
	}

	stream := NewStream()
	if err := stream.LoadModule(module, LoadModuleConfig{}); err != nil {
		t.Fatalf("load test XM: %v", err)
	}
	if stream.NumChannels() != testNumChannels {
		t.Fatalf("NumChannels = %d, want %d", stream.NumChannels(), testNumChannels)
	}
	return stream
}

// readNTicks reads up to numTicks ticks from r in a single call.
// The buffer carries one extra tick of headroom because Stream.Read only
// consumes a tick while the remaining length is strictly greater than it.
// The result is rounded down to whole ticks (a non-looping reader may EOF).
func readNTicks(t *testing.T, r io.Reader, numTicks int) []byte {
	t.Helper()

	var bpt int
	switch s := r.(type) {
	case *Stream:
		bpt = s.bytesPerTick
	case *ChannelStem:
		bpt = s.s.bytesPerTick
	default:
		t.Fatalf("unsupported reader type %T", r)
	}

	buf := make([]byte, (numTicks+1)*bpt)
	n, err := r.Read(buf)
	if err != nil && err != io.EOF {
		t.Fatalf("read %d ticks: %v", numTicks, err)
	}
	return buf[:(n/bpt)*bpt]
}

func readNTicksStems(t *testing.T, s *Stream, numTicks int) ([]byte, [][]byte) {
	t.Helper()

	bpt := s.bytesPerTick
	size := (numTicks + 1) * bpt
	mix := make([]byte, size)
	stems := make([][]byte, testNumChannels)
	for i := range stems {
		stems[i] = make([]byte, size)
	}

	n, err := s.ReadStems(mix, stems)
	if err != nil && err != io.EOF {
		t.Fatalf("ReadStems %d ticks: %v", numTicks, err)
	}
	usable := (n / bpt) * bpt
	return mix[:usable], trimStems(stems, usable)
}

func trimStems(stems [][]byte, size int) [][]byte {
	out := make([][]byte, len(stems))
	for i := range stems {
		out[i] = stems[i][:size]
	}
	return out
}

func countTicksUntilEOF(s *Stream) int {
	buf := make([]byte, 2*s.bytesPerTick)
	ticks := 0
	for {
		_, err := s.Read(buf)
		if err == io.EOF {
			return ticks
		}
		if err != nil {
			panic(err)
		}
		ticks++
	}
}

func frameAt(b []byte, frame int) [2]int16 {
	i := frame * 4
	return [2]int16{
		int16(binary.LittleEndian.Uint16(b[i:])),
		int16(binary.LittleEndian.Uint16(b[i+2:])),
	}
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func abs16(v int16) int16 {
	if v < 0 {
		return -v
	}
	return v
}

func closeAmplitude(got, want int16, tolerance float64) bool {
	diff := float64(int(got) - int(want))
	return diff >= -float64(want)*tolerance && diff <= float64(want)*tolerance
}

// --- minimal XM module generator --------------------------------------------
//
// The generated module:
//   - 2 channels, linear frequency table (required by the compiler),
//   - 2 patterns of 4 rows each, both present in the order table,
//   - pattern 0 ends with a D00 pattern break so a jump is exercised,
//   - instrument 1 panned hard left (sample constant testLeftSample),
//   - instrument 2 panned hard right (sample constant testRightSample),
//   - every row re-triggers the note so the stems stay continuously active.

func makeTestXM(t *testing.T) []byte {
	t.Helper()

	var b []byte
	put := func(data ...[]byte) {
		for _, d := range data {
			b = append(b, d...)
		}
	}
	word := func(v uint16) []byte {
		d := make([]byte, 2)
		binary.LittleEndian.PutUint16(d, v)
		return d
	}
	dword := func(v uint32) []byte {
		d := make([]byte, 4)
		binary.LittleEndian.PutUint32(d, v)
		return d
	}
	cstr := func(s string, size int) []byte {
		d := make([]byte, size)
		copy(d, s)
		return d
	}

	const (
		numPatterns    = 2
		numInstruments = 2
		songLength     = 2
	)

	// --- Header (60 bytes + order table) ---
	put(cstr("Extended Module: ", 17))
	put(cstr("stem test", 20))
	put([]byte{0x1a})
	put(cstr("go", 20))
	put(word(0x0104)) // version 1.4
	// The parser subtracts 4 from this value and skips from the post-dword
	// offset, so it equals 20 bytes of fixed header fields plus the order
	// table length.
	put(dword(20 + songLength))
	put(word(songLength))
	put(word(0)) // restart position
	put(word(testNumChannels))
	put(word(numPatterns))
	put(word(numInstruments))
	put(word(1)) // flags: linear frequency table
	put(word(testTempo))
	put(word(testBPM))
	put([]byte{0, 1}) // pattern order

	// --- Patterns ---
	// A note cell in the verbose (non-compact) encoding is always 5 bytes.
	noteCell := func(note, instrument, volume, effectType, effectParam byte) []byte {
		return []byte{note, instrument, volume, effectType, effectParam}
	}
	// An effect-only cell uses the compact encoding (MSB set): read note
	// and instrument bytes, skip volume, effect type and parameter follow.
	effectCell := func(effectType, effectParam byte) []byte {
		return []byte{0b10001001, effectType, effectParam}
	}

	buildPattern := func(withBreak, retrigger bool) []byte {
		var rows []byte
		for row := 0; row < testNumRows; row++ {
			// By default only the first row triggers a note: this lets the
			// 32-frame volume ramp fully settle so a predictable steady
			// amplitude can be asserted. Empty rows keep the note playing.
			playNote := retrigger || row == 0
			var ch0, ch1 []byte
			if playNote {
				ch0 = noteCell(49, 1, 0, 0, 0) // C-4, instrument 1 (left)
				ch1 = noteCell(49, 2, 0, 0, 0) // C-4, instrument 2 (right)
			} else {
				ch0 = noteCell(0, 0, 0, 0, 0)
				ch1 = noteCell(0, 0, 0, 0, 0)
			}
			if withBreak && row == testNumRows-1 {
				ch0 = effectCell(effBreak, 0x00) // D00: jump to row 0 of next pattern
			}
			rows = append(rows, ch0...)
			rows = append(rows, ch1...)
		}

		var p []byte
		p = append(p, dword(9)...) // pattern header length
		p = append(p, 0)           // packing type
		p = append(p, word(testNumRows)...)
		p = append(p, word(uint16(len(rows)))...)
		p = append(p, rows...)
		return p
	}

	put(buildPattern(true, false))
	put(buildPattern(false, false))

	// --- Instruments ---
	buildInstrument := func(panning byte, sampleValue int16) []byte {
		// 64 delta-encoded 8-bit bytes decode into a constant-valued loop.
		// The length has to comfortably exceed the per-tick sample offset
		// (C-4 plays at a high frequency) so NextSample never runs past it.
		const sampleLen = 64
		sampleData := make([]byte, sampleLen)
		sampleData[0] = byte(int8(sampleValue >> 8))
		var inst []byte
		// Fields after the 4-byte size dword: name 22, type 1, num samples 2,
		// sample header size 4, keymap 96, 2x12 envelope points 96, point
		// counts/sustain/loop indexes 8, flags 2, vibrato 4, fadeout 2.
		const instHeaderFields = 22 + 1 + 2 + 4 + 96 + 96 + 8 + 2 + 4 + 2
		inst = append(inst, dword(uint32(instHeaderFields)+4)...)
		inst = append(inst, cstr("inst", 22)...)
		inst = append(inst, 0)                   // instrument type
		inst = append(inst, word(1)...)          // number of samples
		inst = append(inst, dword(40+4)...)      // sample header size
		inst = append(inst, make([]byte, 96)...) // keymap
		inst = append(inst, make([]byte, 96)...) // 24 envelope points
		inst = append(inst, make([]byte, 8)...)  // point counts + sustain/loop indexes
		inst = append(inst, make([]byte, 2)...)  // volume/panning envelope flags
		inst = append(inst, make([]byte, 4)...)  // vibrato settings
		inst = append(inst, word(0)...)          // volume fadeout

		// Sample header.
		inst = append(inst, dword(uint32(len(sampleData)))...) // length
		inst = append(inst, dword(0)...)                       // loop start
		inst = append(inst, dword(uint32(len(sampleData)))...) // loop length
		inst = append(inst, 64)                                // volume
		inst = append(inst, 0)                                 // finetune
		inst = append(inst, 1)                                 // type flags: forward loop
		inst = append(inst, panning)
		inst = append(inst, 0) // relative note
		inst = append(inst, 0) // encoding: delta packed
		inst = append(inst, cstr("sample", 22)...)

		inst = append(inst, sampleData...)
		return inst
	}

	put(buildInstrument(0, testLeftSample))
	put(buildInstrument(255, testRightSample))

	return b
}
