package xm_test

import (
	"crypto/sha256"
	"fmt"
	"io"
	"testing"

	"github.com/quasilyte/xm"
	"github.com/quasilyte/xm/xmfile"
)

// makeLinearFeatureModule builds a module that exercises notes, arpeggio,
// vibrato, portamento, tone portamento and volume slides.
func makeLinearFeatureModule() *xmfile.Module {
	pat := make([]byte, 64)
	for i := range pat {
		pat[i] = byte((i*37+11)%251 + 1)
	}
	inst := xmfile.Instrument{
		Samples: []xmfile.InstrumentSample{{
			Length:     64,
			LoopStart:  0,
			LoopLength: 64,
			Volume:     64,
			Finetune:   32,
			TypeFlags:  1,
			Panning:    128,
			Format:     xmfile.SampleFormatDeltaPacked,
			Data:       pat,
		}},
	}
	notes := []xmfile.PatternNote{
		{},
		{Note: 49, Instrument: 1},
		{EffectType: 0x00, EffectParameter: 0x37},
		{Note: 52, Instrument: 1},
		{EffectType: 0x01, EffectParameter: 0x08},
		{EffectType: 0x04, EffectParameter: 0x8F},
		{Note: 57, Instrument: 1, Volume: 0x40},
		{EffectType: 0x03, EffectParameter: 0x04},
		{Note: 61, Instrument: 1, EffectType: 0x0A, EffectParameter: 0x08},
		{Note: 64, Instrument: 1},
		{EffectType: 0x0E, EffectParameter: 0x13},
		{Note: 45, Instrument: 1},
	}
	for i := range notes {
		notes[i].ID = uint16(i)
	}
	ids := make([]uint16, len(notes))
	for i := range notes {
		ids[i] = uint16(i)
	}
	rows := make([]xmfile.PatternRow, 16)
	for i := range rows {
		rows[i].Notes = []uint16{ids[0]}
	}
	rows[0].Notes[0] = ids[1]
	rows[1].Notes[0] = ids[2]
	rows[2].Notes[0] = ids[3]
	rows[3].Notes[0] = ids[4]
	rows[4].Notes[0] = ids[5]
	rows[5].Notes[0] = ids[6]
	rows[6].Notes[0] = ids[7]
	rows[7].Notes[0] = ids[8]
	rows[8].Notes[0] = ids[9]
	rows[9].Notes[0] = ids[10]
	rows[10].Notes[0] = ids[11]
	return &xmfile.Module{
		Name:           "linear-feature",
		Version:        [2]byte{1, 4},
		SongLength:     1,
		NumChannels:    1,
		NumPatterns:    1,
		NumInstruments: 1,
		Flags:          1,
		DefaultTempo:   6,
		DefaultBPM:     120,
		PatternOrder:   []uint8{0},
		Patterns:       []xmfile.Pattern{{Rows: rows}},
		Notes:          notes,
		Instruments:    []xmfile.Instrument{inst},
	}
}

func TestFrequencyModes_LinearUnchanged(t *testing.T) {
	s := xm.NewStream()
	if err := s.LoadModule(makeLinearFeatureModule(), xm.LoadModuleConfig{}); err != nil {
		t.Fatal(err)
	}
	var pcm []byte
	for {
		buf := make([]byte, 4096)
		n, err := s.Read(buf)
		pcm = append(pcm, buf[:n]...)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	// This hash was captured from the implementation that predates
	// the Amiga frequency mode support. The linear mode output must not
	// change, byte for byte.
	const wantLen = 352896
	const wantSHA = "445da269a9c9667b14405097a4818ae78cf2b05cc310228a2222459057581236"
	if len(pcm) != wantLen {
		t.Fatalf("the linear mode PCM size changed: %d, want %d", len(pcm), wantLen)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(pcm)); got != wantSHA {
		t.Fatalf("the linear mode PCM data changed:\n got %s\nwant %s", got, wantSHA)
	}
}
