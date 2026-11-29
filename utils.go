package xm

import (
	"math"
)

type numeric interface {
	uint8 | int | float64
}

func slideTowards[T numeric](v, goal, delta T) T {
	if v > goal {
		return clampMin(v-delta, goal)
	}
	if v < goal {
		return clampMax(v+delta, goal)
	}
	return v
}

func lerp(u, v, t float64) float64 {
	return u + t*(v-u)
}

func clampMin[T numeric](v, min T) T {
	if v < min {
		return min
	}
	return v
}

func clampMax[T numeric](v, max T) T {
	if v > max {
		return max
	}
	return v
}

func clamp[T numeric](v, min, max T) T {
	if v < min {
		return min
	}
	if v > max {
		return max
	}
	return v
}

func abs(x float64) float64 {
	if x < 0 {
		return -x
	}
	return x
}

func calcSecondsPerRow(ticksPerRow int, bpm float64) float64 {
	ticksPerSecond := bpm * 0.4
	return 1 / (ticksPerSecond / float64(ticksPerRow))
}

func calcSamplesPerTick(sampleRate, bpm float64) (samplesPerTick float64, bytesPerTick int) {
	samplesPerTick = math.Round(sampleRate / (bpm * 0.4))
	const (
		channels       = 2
		bytesPerSample = 2
	)
	bytesPerTick = int(samplesPerTick) * channels * bytesPerSample
	return samplesPerTick, bytesPerTick
}

func waveform(step uint8) float64 {
	return -math.Sin(2 * 3.141592 * float64(step) / 0x40)
}

// calcRealNote converts a 1-based XM note (that has no instrument applied yet)
// into a 0-based note index that accounts for the instrument relative note
// and finetune. This is the linear frequency table note representation.
func calcRealNote(fnote float64, inst *instrument) float64 {
	var frelativeNote float64
	var ffinetune float64
	if inst != nil {
		frelativeNote = float64(inst.relativeNote)
		ffinetune = float64(inst.finetune)
	}
	return (fnote + frelativeNote + ffinetune/128) - 1
}

func linearPeriod(note float64) float64 {
	return 7680.0 - note*64.0
}

func linearFrequency(period float64) float64 {
	return 8363.0 * math.Pow(2, (4608-period)/768)
}

// amigaMinPeriod is a counterpart of the linear XM_MINPERIOD=50.
// It keeps the playback frequency finite for very short Amiga periods.
const amigaMinPeriod = 1.0

// amigaPeriodTableSize is large enough to hold the periods of all valid XM notes
// with any finetune value (the highest index used is below 1600).
// The table is a bit larger so the out-of-range note indexes can be clamped
// to a valid entry instead of a zero period that would produce a zero frequency.
const amigaPeriodTableSize = 16 * (10*12 + 2)

// amigaPeriodTable maps a note index (the 0-based note multiplied by 16 plus
// the finetune offset in the [-16; 15] range) to an Amiga period.
//
// The period of index i is 1712*2^((784-i)/192); a period is inversely
// proportional to the frequency, so every finetune step (1/16 of a semitone)
// changes the pitch by 2^(-1/192) and every semitone changes it by 2^(-1/12).
// This is the same period table that Fasttracker II uses for the Amiga
// frequency mode.
var amigaPeriodTable = func() [amigaPeriodTableSize]uint16 {
	var table [amigaPeriodTableSize]uint16
	for i := range table {
		table[i] = uint16(math.Round(1712.0 * math.Exp2(float64(784-i)/192.0)))
	}
	return table
}()

// amigaPeriod returns the Amiga period for the 0-based note and the 5-bit
// finetune value (in the [-16; 15] range).
//
// The note can be fractional, but only its integer part is used: the fine
// pitch resolution is encoded in the finetune value.
func amigaPeriod(note float64, finetune int) uint16 {
	index := int(note)*16 + finetune + 16
	if index < 0 {
		index = 0
	} else if index >= len(amigaPeriodTable) {
		index = len(amigaPeriodTable) - 1
	}
	return amigaPeriodTable[index]
}

// amigaFrequency converts an Amiga period into a playback frequency in Hz.
// A period of 1712 corresponds to the C-4 note at 8363 Hz.
func amigaFrequency(period float64) float64 {
	if period <= 0 {
		return 0
	}
	return 8363.0 * 1712.0 / period
}

// calcNotePeriod returns the period of the given 1-based XM note as it's
// represented by the selected frequency table.
//
// The periods from different tables are not interchangeable: the linear
// period is a semitone-linear value while the Amiga period is inversely
// proportional to the frequency. Their associated pitch quantization and
// effect behavior are different as well.
func calcNotePeriod(linearTable bool, fnote float64, inst *instrument) float64 {
	if linearTable {
		return linearPeriod(calcRealNote(fnote, inst))
	}
	note := fnote - 1
	finetune := 0
	if inst != nil {
		note += float64(inst.relativeNote)
		finetune = int(inst.finetune) >> 3 // Only 5 finetune bits are used by the XM replayers.
	}
	return float64(amigaPeriod(note, finetune))
}

func envelopeLerp(a, b envelopePoint, frame int) float64 {
	if frame <= a.frame {
		return a.value
	}
	if frame >= b.frame {
		return b.value
	}
	p := float64(frame-a.frame) / float64(b.frame-a.frame)
	return a.value*(1-p) + b.value*p
}

func putPCM(buf []byte, left, right uint16) {
	_ = buf[3] // Early bound check
	buf[0] = byte(left)
	buf[1] = byte(left >> 8)
	buf[2] = byte(right)
	buf[3] = byte(right >> 8)
}
