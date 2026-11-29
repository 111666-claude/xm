package xm_test

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"testing"

	"github.com/quasilyte/xm"
	"github.com/quasilyte/xm/xmfile"
)

// makeTestModule builds a 2-channel, 3-pattern module.
//
// Pattern 0 has a note on the very first row and a BPM change on the second row.
// Pattern 1 is silent and introduces a pattern break to the last row of pattern 2.
// Pattern 2 has a note on its last row.
//
// This gives us a stream that:
//   - has notes (and thus non-zero PCM data);
//   - changes its bytes per tick in the middle of the playback;
//   - has a jump that is executed exactly at the pattern boundary.
func makeTestModule() *xmfile.Module {
	const (
		channels    = 2
		numPatterns = 3
	)

	// A sample that produces a non-constant signal, so any misalignment
	// or lost sample would be easily detected by a byte comparison.
	sampleData := make([]byte, 64)
	v := int8(0)
	for i := range sampleData {
		v += int8(1 + i%7)
		sampleData[i] = uint8(v)
	}

	sample := xmfile.InstrumentSample{
		Length:     len(sampleData),
		LoopStart:  0,
		LoopLength: len(sampleData),
		Volume:     64,
		TypeFlags:  1, // Forward loop.
		Panning:    128,
		Format:     xmfile.SampleFormatDeltaPacked,
		Data:       sampleData,
	}

	inst := xmfile.Instrument{
		Samples: []xmfile.InstrumentSample{sample},
	}

	const patternRows = 8

	patterns := make([]xmfile.Pattern, numPatterns)
	notes := []xmfile.PatternNote{
		// Note 0 is a sentinel empty note, see the parser.
		{},
		{Note: 25, Instrument: 1},
		{EffectType: 0x0F, EffectParameter: 0x96}, // Set BPM to 150.
		{EffectType: 0x0D, EffectParameter: 0x00}, // Pattern break to row 0.
		{Note: 37, Instrument: 1},
	}
	noteIDs := make([]uint16, len(notes))
	for i := range notes {
		notes[i].ID = uint16(i)
		noteIDs[i] = uint16(i)
	}

	// Pattern 0: note on row 0, BPM change on row 1.
	{
		pat := xmfile.Pattern{Rows: make([]xmfile.PatternRow, patternRows)}
		for i := range pat.Rows {
			pat.Rows[i].Notes = make([]uint16, channels)
		}
		pat.Rows[0].Notes[0] = noteIDs[1]
		pat.Rows[1].Notes[0] = noteIDs[2]
		patterns[0] = pat
	}

	// Pattern 1: pattern break on the first row.
	{
		pat := xmfile.Pattern{Rows: make([]xmfile.PatternRow, patternRows)}
		for i := range pat.Rows {
			pat.Rows[i].Notes = make([]uint16, channels)
		}
		pat.Rows[0].Notes[0] = noteIDs[3]
		patterns[1] = pat
	}

	// Pattern 2: note on the last row.
	{
		pat := xmfile.Pattern{Rows: make([]xmfile.PatternRow, patternRows)}
		for i := range pat.Rows {
			pat.Rows[i].Notes = make([]uint16, channels)
		}
		pat.Rows[patternRows-1].Notes[1] = noteIDs[4]
		patterns[2] = pat
	}

	return &xmfile.Module{
		Name:           "test",
		Version:        [2]byte{1, 4},
		SongLength:     3,
		NumChannels:    channels,
		NumPatterns:    numPatterns,
		NumInstruments: 1,
		Flags:          1, // Linear frequency table.
		DefaultTempo:   6,
		DefaultBPM:     120,
		PatternOrder:   []uint8{0, 1, 2},
		Patterns:       patterns,
		Notes:          notes,
		Instruments:    []xmfile.Instrument{inst},
	}
}

func newTestStream(t *testing.T) *xm.Stream {
	t.Helper()

	m := makeTestModule()
	s := xm.NewStream()
	if err := s.LoadModule(m, xm.LoadModuleConfig{}); err != nil {
		t.Fatalf("load module: %v", err)
	}
	return s
}

// newLoadedStream returns a stream and the module it was loaded with.
// Some tests need both the original and the compiled module.
func newLoadedStream(t *testing.T) (*xm.Stream, *xmfile.Module) {
	t.Helper()

	m := makeTestModule()
	s := xm.NewStream()
	if err := s.LoadModule(m, xm.LoadModuleConfig{}); err != nil {
		t.Fatalf("load module: %v", err)
	}
	return s, m
}

type readResult struct {
	pcm    []byte
	events []xm.StreamEvent
	err    error
}

// readAll reads the whole stream until EOF using the given chunk size.
// Zero or negative chunkSize means "read everything in one go".
func readAll(t *testing.T, s *xm.Stream, chunkSize int) readResult {
	t.Helper()

	var result readResult

	// Record every event with all the details we may want to compare.
	s.SetEventHandler(func(e xm.StreamEvent) {
		result.events = append(result.events, e)
	})

	for {
		var buf []byte
		if chunkSize <= 0 {
			// A sufficiently big buffer to fit the whole module.
			buf = make([]byte, 1<<20)
		} else {
			buf = make([]byte, chunkSize)
		}
		n, err := s.Read(buf)
		if n < 0 || n > len(buf) {
			t.Fatalf("invalid Read result: n=%d, len(buf)=%d", n, len(buf))
		}
		result.pcm = append(result.pcm, buf[:n]...)
		if err == io.EOF {
			result.err = err
			break
		}
		if err != nil {
			t.Fatalf("unexpected Read error: %v", err)
		}
		if n == 0 {
			t.Fatalf("Read returned 0 bytes with no error")
		}
	}

	return result
}

func compareReadResults(t *testing.T, chunkSize int, want, have readResult) {
	t.Helper()

	if len(want.pcm) != len(have.pcm) {
		t.Fatalf("chunk=%d: PCM size mismatch: %d != %d", chunkSize, len(have.pcm), len(want.pcm))
	}
	if len(want.events) != len(have.events) {
		t.Fatalf("chunk=%d: event count mismatch: %d != %d\nwant: %v\nhave: %v",
			chunkSize, len(have.events), len(want.events), want.events, have.events)
	}

	for i := range want.pcm {
		if want.pcm[i] != have.pcm[i] {
			t.Fatalf("chunk=%d: PCM mismatch at byte %d: %02X != %02X",
				chunkSize, i, have.pcm[i], want.pcm[i])
		}
	}

	for i := range want.events {
		if !sameEvent(want.events[i], have.events[i]) {
			t.Fatalf("chunk=%d: event %d mismatch:\nwant: %s\nhave: %s",
				chunkSize, i, formatEvent(want.events[i]), formatEvent(have.events[i]))
		}
	}
}

func formatEvent(e xm.StreamEvent) string {
	switch e.Kind {
	case xm.EventNote:
		note, inst, vol := e.NoteEventData()
		return fmt.Sprintf("{note ch=%d time=%f note=%d inst=%d vol=%f}",
			e.Channel, e.Time, note, inst, vol)
	case xm.EventSync:
		return fmt.Sprintf("{sync time=%f data=%f}", e.Time, e.SyncEventData())
	default:
		return fmt.Sprintf("{unknown kind=%d}", e.Kind)
	}
}

func sameEvent(a, b xm.StreamEvent) bool {
	if a.Kind != b.Kind || a.Channel != b.Channel || a.Time != b.Time {
		return false
	}
	switch a.Kind {
	case xm.EventNote:
		aNote, aInst, aVol := a.NoteEventData()
		bNote, bInst, bVol := b.NoteEventData()
		return aNote == bNote && aInst == bInst && aVol == bVol
	case xm.EventSync:
		return a.SyncEventData() == b.SyncEventData()
	default:
		return false
	}
}

// readAllTickChunks reads the stream using the current tick size as
// a chunk size. Since the BPM can change dynamically, the chunk size
// is re-queried before every Read call.
func readAllTickChunks(t *testing.T, s *xm.Stream) readResult {
	t.Helper()

	var result readResult
	s.SetEventHandler(func(e xm.StreamEvent) {
		result.events = append(result.events, e)
	})

	for {
		buf := make([]byte, s.GetInfo().BytesPerTick)
		n, err := s.Read(buf)
		result.pcm = append(result.pcm, buf[:n]...)
		if err == io.EOF {
			result.err = err
			break
		}
		if err != nil {
			t.Fatalf("unexpected Read error: %v", err)
		}
		if n == 0 {
			t.Fatalf("Read returned 0 bytes with no error")
		}
	}

	return result
}

func TestReadChunkSizes(t *testing.T) {
	// The reference read: a single buffer that is big enough
	// to fit the entire module PCM data.
	refStream, m := newLoadedStream(t)
	ref := readAll(t, refStream, 0)
	if len(ref.pcm) == 0 {
		t.Fatal("reference read produced no PCM data")
	}
	if ref.err != io.EOF {
		t.Fatalf("reference read: unexpected error: %v", ref.err)
	}
	if !hasEventKind(ref.events, xm.EventNote) {
		t.Fatal("reference read produced no note events")
	}

	// The test module is not changing its BPM at the very beginning,
	// but the BPM change effect must be applied during the playback.
	hasBPMChange := false
	for _, n := range m.Notes {
		if n.EffectType == 0x0F && n.EffectParameter > 0x1F {
			hasBPMChange = true
		}
	}
	if !hasBPMChange {
		t.Fatal("test module has no BPM change effect")
	}

	chunkSizes := []int{1, 2, 3, 4, 5, 7, 17, 32, 100, 1000, 2208, 4096, 65536, 1 << 20}
	for _, chunkSize := range chunkSizes {
		chunkSize := chunkSize
		t.Run(fmt.Sprintf("chunk=%d", chunkSize), func(t *testing.T) {
			s := newTestStream(t)
			have := readAll(t, s, chunkSize)
			if have.err != io.EOF {
				t.Fatalf("unexpected error: %v", have.err)
			}
			compareReadResults(t, chunkSize, ref, have)

			assertBPMChangeApplied(t, have, m, chunkSize)
		})
	}

	// The same comparison, but the chunk size is the current tick size.
	t.Run("tick-chunks", func(t *testing.T) {
		s := newTestStream(t)
		have := readAllTickChunks(t, s)
		if have.err != io.EOF {
			t.Fatalf("unexpected error: %v", have.err)
		}
		compareReadResults(t, 0, ref, have)
	})
}

func hasEventKind(events []xm.StreamEvent, kind xm.StreamEventKind) bool {
	for _, e := range events {
		if e.Kind == kind {
			return true
		}
	}
	return false
}

// assertBPMChangeApplied checks that the BPM change effect was applied
// and that it affected the resulting PCM data, regardless of the
// chunk size used to read the stream.
func assertBPMChangeApplied(t *testing.T, result readResult, m *xmfile.Module, chunkSize int) {
	t.Helper()

	// The new BPM is higher, so the ticks are shorter. The stream must be
	// shorter than it would be if the BPM was never changed, but it still
	// needs to be longer than a stream in which every tick uses the new BPM.
	baseBytesPerTick := calcBytesPerTickForTest(t, m.DefaultBPM)
	changedBytesPerTick := calcBytesPerTickForTest(t, 150)
	if changedBytesPerTick >= baseBytesPerTick {
		t.Fatalf("test module is expected to increase the BPM")
	}

	// The test module plays 17 rows in total: 8 rows of pattern 0,
	// 1 row of pattern 1 (it breaks to the pattern 2) and 8 rows of pattern 2.
	const totalRows = 8 + 1 + 8
	numTicks := totalRows * m.DefaultTempo
	minSize := numTicks * changedBytesPerTick
	maxSize := numTicks * baseBytesPerTick
	if len(result.pcm) <= minSize || len(result.pcm) >= maxSize {
		t.Fatalf("chunk=%d: PCM size %d is outside of the expected range (%d, %d)",
			chunkSize, len(result.pcm), minSize, maxSize)
	}
}

// calcBytesPerTickForTest mirrors the stream's bytes-per-tick calculation.
func calcBytesPerTickForTest(t *testing.T, bpm int) int {
	t.Helper()

	samplesPerTick := math.Round(44100 / (float64(bpm) * 0.4))
	return int(samplesPerTick) * 2 * 2
}

func TestReadProgress(t *testing.T) {
	s := newTestStream(t)

	const chunkSize = 17
	var pcm []byte
	for {
		buf := make([]byte, chunkSize)
		n, err := s.Read(buf)
		pcm = append(pcm, buf[:n]...)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}

		pos, err := s.Seek(0, io.SeekCurrent)
		if err != nil {
			t.Fatalf("seek: %v", err)
		}
		if int(pos) != len(pcm) {
			t.Fatalf("unexpected stream position: %d, want %d", pos, len(pcm))
		}
	}

	// Reading after EOF should keep returning EOF.
	buf := make([]byte, chunkSize)
	if n, err := s.Read(buf); n != 0 || err != io.EOF {
		t.Fatalf("read after EOF: n=%d, err=%v", n, err)
	}

	// The final position should match the total PCM size.
	pos, err := s.Seek(0, io.SeekCurrent)
	if err != nil {
		t.Fatalf("seek: %v", err)
	}
	if int(pos) != len(pcm) {
		t.Fatalf("unexpected final position: %d, want %d", pos, len(pcm))
	}
}

func TestReadZeroLength(t *testing.T) {
	s := newTestStream(t)
	if n, err := s.Read(nil); n != 0 || err != nil {
		t.Fatalf("read nil: n=%d, err=%v", n, err)
	}
	if n, err := s.Read([]byte{}); n != 0 || err != nil {
		t.Fatalf("read empty: n=%d, err=%v", n, err)
	}
}

func TestReadRewind(t *testing.T) {
	refStream := newTestStream(t)
	ref := readAll(t, refStream, 0)

	s := newTestStream(t)
	const chunkSize = 3

	// Read a small part of the stream to make sure
	// that a partially consumed tick is pending.
	buf := make([]byte, chunkSize*7)
	if _, err := s.Read(buf); err != nil {
		t.Fatalf("read: %v", err)
	}

	s.Rewind()

	have := readAll(t, s, chunkSize)
	if have.err != io.EOF {
		t.Fatalf("unexpected error: %v", have.err)
	}

	// Compare the PCM data only: the rewind produces its own sync event.
	if !bytes.Equal(ref.pcm, have.pcm) {
		t.Fatal("PCM mismatch after rewind")
	}
}

func TestRewindEvent(t *testing.T) {
	s := newTestStream(t)

	var syncEvents []xm.StreamEvent
	s.SetEventHandler(func(e xm.StreamEvent) {
		if e.Kind == xm.EventSync {
			syncEvents = append(syncEvents, e)
		}
	})

	if _, err := s.Read(make([]byte, 3)); err != nil {
		t.Fatalf("read: %v", err)
	}

	s.Rewind()
	if len(syncEvents) != 1 {
		t.Fatalf("expected 1 sync event after rewind, got %d", len(syncEvents))
	}
	if got := syncEvents[0].SyncEventData(); got != 0 {
		t.Fatalf("unexpected sync event time: %f", got)
	}
}

func TestReadRewindWithPendingTick(t *testing.T) {
	s := newTestStream(t)

	// Consume less than a single tick: the rest of the tick becomes pending,
	// so it must be discarded by the rewind.
	if _, err := s.Read(make([]byte, 1)); err != nil {
		t.Fatalf("read: %v", err)
	}
	s.SetEventHandler(func(e xm.StreamEvent) {})
	if _, err := s.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("seek: %v", err)
	}

	have := readAll(t, s, 1)
	if have.err != io.EOF {
		t.Fatalf("unexpected error: %v", have.err)
	}

	refStream := newTestStream(t)
	ref := readAll(t, refStream, 0)
	if !bytes.Equal(ref.pcm, have.pcm) {
		t.Fatal("PCM mismatch after rewind")
	}
}

func TestReadLoop(t *testing.T) {
	// The reference data: the module played from the very beginning.
	refStream := newTestStream(t)
	ref := readAll(t, refStream, 0)

	s := newTestStream(t)
	s.SetLooping(true)

	// Compare the event stream as well.
	var events []xm.StreamEvent
	s.SetEventHandler(func(e xm.StreamEvent) {
		events = append(events, e)
	})

	// Read a bit more than the whole module, so we cross the loop boundary.
	buf := make([]byte, len(ref.pcm)+123)
	n, err := s.Read(buf)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if n != len(buf) {
		t.Fatalf("read %d bytes, want %d", n, len(buf))
	}
	s.SetEventHandler(nil)

	// The stream must not end and its data must be the
	// module data played from the very beginning.
	for i := range buf {
		if buf[i] != ref.pcm[i%len(ref.pcm)] {
			t.Fatalf("PCM mismatch at byte %d", i)
		}
	}

	// Playback events must be produced exactly once per loop,
	// as if we played the whole module once and then rewound it.
	// The sync events that are paired with rewinds are filtered out
	// as they don't describe the playback content.
	var refPlayback []xm.StreamEvent
	for _, e := range ref.events {
		if e.Kind != xm.EventSync {
			refPlayback = append(refPlayback, e)
		}
	}
	if len(refPlayback) == 0 {
		t.Fatal("no playback events in a single loop")
	}
	var loopPlayback []xm.StreamEvent
	for _, e := range events {
		if e.Kind != xm.EventSync {
			loopPlayback = append(loopPlayback, e)
		}
	}
	for i := range loopPlayback {
		want := refPlayback[i%len(refPlayback)]
		if !sameEvent(want, loopPlayback[i]) {
			t.Fatalf("playback event %d mismatch across the loop boundary:\nwant: %s\nhave: %s",
				i, formatEvent(want), formatEvent(loopPlayback[i]))
		}
	}
}
