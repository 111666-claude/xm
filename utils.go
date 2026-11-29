package xm

import (
	"errors"
	"math"
)

const (
	// numOutputChannels is the number of PCM channels this player produces.
	// The output is always stereo.
	numOutputChannels = 2

	// bytesPerPCMSample is the size of a single 16-bit PCM sample.
	bytesPerPCMSample = 2

	// pcmFrameBytes is the size of one stereo 16-bit PCM frame (L+R).
	pcmFrameBytes = numOutputChannels * bytesPerPCMSample

	// defaultSampleRate is used when the caller leaves SampleRate at zero.
	defaultSampleRate uint = 44100
)

// supportedSampleRates lists the device sample rates that can be selected
// via LoadModuleConfig.SampleRate.
var supportedSampleRates = map[uint]bool{
	32000: true,
	44100: true,
	48000: true,
}

// validateSampleRate normalizes and validates the configured sample rate.
//
// A zero value selects the default 44100 Hz rate. Any other rate that is not
// explicitly supported is rejected.
func validateSampleRate(rate uint) (uint, error) {
	if rate == 0 {
		return defaultSampleRate, nil
	}
	if !supportedSampleRates[rate] {
		return 0, errors.New("unsupported sample rate (only 32000, 44100 and 48000 are supported)")
	}
	return rate, nil
}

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

func ticksPerSecond(bpm float64) float64 {
	return bpm * 0.4
}

func calcSecondsPerRow(ticksPerRow int, bpm float64) float64 {
	return 1 / (ticksPerSecond(bpm) / float64(ticksPerRow))
}

func calcSamplesPerTick(sampleRate, bpm float64) (samplesPerTick float64, bytesPerTick int) {
	samplesPerTick = math.Round(sampleRate / (bpm * 0.4))
	bytesPerTick = int(samplesPerTick) * pcmFrameBytes
	return samplesPerTick, bytesPerTick
}

func waveform(step uint8) float64 {
	return -math.Sin(2 * 3.141592 * float64(step) / 0x40)
}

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
