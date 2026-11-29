package xm

// This file implements the instrument auto-vibrato, also known as
// the "vibrato" instrument header settings.
//
// The auto-vibrato is applied on top of any pattern vibrato/portamento
// effects; it doesn't need a pattern effect to run. The implementation
// follows the FastTracker II behavior:
//   - the wave position advances by vibratoRate on every playback tick;
//   - the modulation depth is measured in linear period units
//     (a semitone is 64 units, so depth 16 means ±1/4 semitone);
//   - a non-zero vibratoSweep ramps the depth from zero to its full
//     value during the first vibratoSweep ticks of the note;
//   - a key-off stops the sweep but keeps the wave running.
//
// All the state is per-channel, so the vibrato phase never leaks
// between the channels.

// autoVibratoSineTab is the 256-step sine table used by the instrument
// auto-vibrato. It's the same table as in FT2: values are in [-64; 64]
// and the wave goes down first. The values are period offsets, so a
// negative value makes the pitch go up.
var autoVibratoSineTab = [256]int8{
	0, -2, -3, -5, -6, -8, -9, -11, -12, -14, -16, -17, -19, -20, -22, -23,
	-24, -26, -27, -29, -30, -32, -33, -34, -36, -37, -38, -39, -41, -42, -43, -44,
	-45, -46, -47, -48, -49, -50, -51, -52, -53, -54, -55, -56, -56, -57, -58, -59,
	-59, -60, -60, -61, -61, -62, -62, -62, -63, -63, -63, -64, -64, -64, -64, -64,
	-64, -64, -64, -64, -64, -64, -63, -63, -63, -62, -62, -62, -61, -61, -60, -60,
	-59, -59, -58, -57, -56, -56, -55, -54, -53, -52, -51, -50, -49, -48, -47, -46,
	-45, -44, -43, -42, -41, -39, -38, -37, -36, -34, -33, -32, -30, -29, -27, -26,
	-24, -23, -22, -20, -19, -17, -16, -14, -12, -11, -9, -8, -6, -5, -3, -2,
	0, 2, 3, 5, 6, 8, 9, 11, 12, 14, 16, 17, 19, 20, 22, 23,
	24, 26, 27, 29, 30, 32, 33, 34, 36, 37, 38, 39, 41, 42, 43, 44,
	45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, 56, 56, 57, 58, 59,
	59, 60, 60, 61, 61, 62, 62, 62, 63, 63, 63, 64, 64, 64, 64, 64,
	64, 64, 64, 64, 64, 64, 63, 63, 63, 62, 62, 62, 61, 61, 60, 60,
	59, 59, 58, 57, 56, 56, 55, 54, 53, 52, 51, 50, 49, 48, 47, 46,
	45, 44, 43, 42, 41, 39, 38, 37, 36, 34, 33, 32, 30, 29, 27, 26,
	24, 23, 22, 20, 19, 17, 16, 14, 12, 11, 9, 8, 6, 5, 3, 2,
}

// autoVibratoWaveform returns the auto-vibrato waveform value at the
// given wave position.
//
// The result is a normalized period offset in the [-1; 1] range;
// a positive value adds to the period, lowering the pitch.
// The waveform kinds are the ones used by the XM instrument header
// (the same formulas as in FT2):
//
//	0 - sine
//	1 - square
//	2 - ramp up
//	3 - ramp down
func autoVibratoWaveform(kind, phase uint8) float64 {
	if kind > 3 {
		// FT2 sanitizes the unknown waveform types to a sine wave.
		kind = 0
	}

	switch kind {
	case 1: // Square.
		if phase < 128 {
			return -1
		}
		return 1

	case 2: // Ramp up.
		v := (((int(phase) >> 1) + 64) & 127) - 64
		return float64(v) * (1.0 / 64.0)

	case 3: // Ramp down.
		v := ((-(int(phase) >> 1)) + 64) & 127
		return (float64(v) - 64) * (1.0 / 64.0)

	default: // Sine.
		return float64(autoVibratoSineTab[phase]) * (1.0 / 64.0)
	}
}

// restartAutoVibrato resets the instrument auto-vibrato state for the
// current instrument.
//
// It's called when the pattern row contains an instrument (with or
// without a note); a note-only row keeps the current phase and a
// key-off doesn't reset anything. A zero vibrato depth disables the
// modulation completely, so the note pitch stays exactly the same as
// if there was no auto-vibrato at all.
func (ch *streamChannel) restartAutoVibrato() {
	ch.autoVibratoPhase = 0
	ch.autoVibratoPeriodOffset = 0
	ch.autoVibratoDepth = 0
	ch.autoVibratoSweepStep = 0

	if ch.inst == nil {
		return
	}

	fullDepth := float64(ch.inst.vibratoDepth)
	if fullDepth == 0 {
		return
	}

	if ch.inst.vibratoSweep == 0 {
		// Start at the full depth.
		ch.autoVibratoDepth = fullDepth
		return
	}

	// The depth is ramped from zero to the full value during
	// the vibratoSweep ticks.
	ch.autoVibratoSweepStep = fullDepth / float64(ch.inst.vibratoSweep)
}

// updateAutoVibrato advances the instrument auto-vibrato by one tick
// and updates autoVibratoPeriodOffset.
//
// A zero depth is a strict no-op, so it never affects the pitch.
func (ch *streamChannel) updateAutoVibrato() {
	inst := ch.inst
	if inst == nil || inst.vibratoDepth == 0 {
		ch.autoVibratoPeriodOffset = 0
		return
	}

	// Like in FT2, the sweep only progresses while the key is on.
	// A key-off freezes the current depth, but the wave keeps moving.
	if ch.autoVibratoSweepStep != 0 && ch.keyOn {
		ch.autoVibratoDepth += ch.autoVibratoSweepStep
		if ch.autoVibratoDepth >= float64(inst.vibratoDepth) {
			ch.autoVibratoDepth = float64(inst.vibratoDepth)
			ch.autoVibratoSweepStep = 0
		}
	}

	// Like in FT2, the wave position is advanced first and then used.
	ch.autoVibratoPhase += inst.vibratoRate
	ch.autoVibratoPeriodOffset = autoVibratoWaveform(inst.vibratoType, ch.autoVibratoPhase) * ch.autoVibratoDepth
}
