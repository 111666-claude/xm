package xm_test

import (
	"io"
	"math"
	"math/cmplx"
	"testing"

	"github.com/quasilyte/xm"
	"github.com/quasilyte/xm/xmfile"
)

// testSampleLen and testSampleCycles define the looped test sample.
// The sample is a sine wave with testSampleCycles full cycles per loop,
// so a note that plays it at the F Hz rate has the F*testSampleCycles/testSampleLen
// fundamental frequency in the output PCM.
const (
	testSampleLen    = 128
	testSampleCycles = 4
)

// buildTestModule creates a small module with a single instrument (a looped
// sine wave) and a single pattern with the given rows.
//
// The linear flag selects the frequency table: true is the linear one,
// false is the Amiga one.
func buildTestModule(t *testing.T, linearTable bool, rows [][]xmfile.PatternNote) *xmfile.Module {
	t.Helper()

	const numChannels = 1

	// An absolute sine sample converted into the delta-packed representation.
	absolute := make([]float64, testSampleLen)
	for i := range absolute {
		absolute[i] = 100 * math.Sin(2*math.Pi*testSampleCycles*float64(i)/testSampleLen)
	}
	sampleData := make([]byte, testSampleLen)
	prev := int8(0)
	for i := range absolute {
		v := int8(math.Round(absolute[i]))
		sampleData[i] = uint8(v - prev)
		prev = v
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

	var notes []xmfile.PatternNote
	noteIDs := make(map[string]uint16)
	intern := func(n xmfile.PatternNote) uint16 {
		key := string([]byte{n.Note, n.Instrument, n.Volume, n.EffectType, n.EffectParameter})
		if id, ok := noteIDs[key]; ok {
			return id
		}
		n.ID = uint16(len(notes))
		id := n.ID
		notes = append(notes, n)
		noteIDs[key] = id
		return id
	}

	// The zero note (an empty one) is always the first one.
	intern(xmfile.PatternNote{})

	patternRows := make([]xmfile.PatternRow, len(rows))
	for i, row := range rows {
		patternRows[i].Notes = make([]uint16, numChannels)
		for j, n := range row {
			patternRows[i].Notes[j] = intern(n)
		}
	}

	flags := uint16(0)
	if linearTable {
		flags = 1
	}

	return &xmfile.Module{
		Name:           "test",
		Version:        [2]byte{1, 4},
		SongLength:     1,
		NumChannels:    numChannels,
		NumPatterns:    1,
		NumInstruments: 1,
		Flags:          flags,
		DefaultTempo:   6,
		DefaultBPM:     120,
		PatternOrder:   []uint8{0},
		Patterns:       []xmfile.Pattern{{Rows: patternRows}},
		Notes:          notes,
		Instruments:    []xmfile.Instrument{inst},
	}
}

// renderModule loads the module and returns the whole PCM stream.
func renderModule(t *testing.T, m *xmfile.Module, config xm.LoadModuleConfig) []byte {
	t.Helper()

	s := xm.NewStream()
	if err := s.LoadModule(m, config); err != nil {
		t.Fatalf("load module: %v", err)
	}
	return renderStream(t, s)
}

func renderStream(t *testing.T, s *xm.Stream) []byte {
	t.Helper()

	var pcm []byte
	for {
		buf := make([]byte, 4096)
		n, err := s.Read(buf)
		pcm = append(pcm, buf[:n]...)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read: %v", err)
		}
	}
	return pcm
}

// pcmFloats converts the 16-bit LE stereo PCM bytes into a mono float slice.
func pcmFloats(pcm []byte) []float64 {
	result := make([]float64, 0, len(pcm)/4)
	for i := 0; i+1 < len(pcm); i += 4 {
		left := float64(int16(uint16(pcm[i]) | uint16(pcm[i+1])<<8))
		right := float64(int16(uint16(pcm[i+2]) | uint16(pcm[i+3])<<8))
		result = append(result, (left+right)/2)
	}
	return result
}

// dominantFrequency estimates the dominant frequency of a signal using the
// zero-crossing rate and then refines it with a DFT peak search around the
// estimate. It's used to check the actual PCM pitch.
func dominantFrequency(t *testing.T, signal []float64, sampleRate float64) float64 {
	t.Helper()

	if len(signal) < 64 {
		t.Fatalf("signal is too short: %d samples", len(signal))
	}

	// Find the mean value and remove it: the DC offset would distort zero crossings.
	mean := 0.0
	for _, v := range signal {
		mean += v
	}
	mean /= float64(len(signal))
	centered := make([]float64, len(signal))
	for i, v := range signal {
		centered[i] = v - mean
	}

	// Find the first and the last crossings to estimate the periods count.
	first := -1
	last := -1
	crossings := 0
	for i := 1; i < len(centered); i++ {
		a, b := centered[i-1], centered[i]
		if (a <= 0 && b > 0) || (a >= 0 && b < 0) {
			if first == -1 {
				first = i
			}
			last = i
			crossings++
		}
	}
	if crossings < 4 {
		t.Fatalf("can't estimate the frequency: only %d zero crossings", crossings)
	}
	periods := float64(crossings-1) / 2
	estimate := periods * sampleRate / float64(last-first)

	// Refine the estimate using a DFT peak search.
	return refineFrequency(t, centered, sampleRate, estimate)
}

// refineFrequency searches for the DFT magnitude peak around the estimate.
func refineFrequency(t *testing.T, signal []float64, sampleRate, estimate float64) float64 {
	t.Helper()

	// Use a limited window: the pitch may change during the playback.
	const windowSize = 4096
	n := len(signal)
	if n > windowSize {
		// Skip the attack part.
		signal = signal[128 : 128+windowSize]
		n = windowSize
	} else if n < 256 {
		t.Fatalf("signal is too short for the frequency refinement: %d", n)
	}

	w := make([]float64, n)
	// Hann window.
	for i := range w {
		w[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/float64(n-1))
	}

	magnitude := func(freq float64) float64 {
		var sum complex128
		step := complex(math.Cos(-2*math.Pi*freq/sampleRate), math.Sin(-2*math.Pi*freq/sampleRate))
		rot := complex(1, 0)
		for i := 0; i < n; i++ {
			sum += complex(signal[i]*w[i], 0) * rot
			rot *= step
		}
		return cmplx.Abs(sum)
	}

	// Coarse to fine search.
	bestFreq := estimate
	bestMag := magnitude(bestFreq)
	step := sampleRate / float64(n) // DFT bin size
	for pass := 0; pass < 3; pass++ {
		for f := bestFreq - 4*step; f <= bestFreq+4*step; f += step / 8 {
			if f <= 0 {
				continue
			}
			m := magnitude(f)
			if m > bestMag {
				bestMag = m
				bestFreq = f
			}
		}
		step /= 8
	}
	return bestFreq
}
