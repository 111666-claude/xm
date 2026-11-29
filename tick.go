package xm

import "math"

// tickScheduler decides how many device frames every rendered XM tick occupies.
//
// XM timing is defined in ticks: ticksPerSecond = bpm * 0.4. At most sample
// rate and BPM combinations the number of frames per tick is not an integer
// (for instance, 32000 Hz at 120 BPM gives 666.666... frames). Rounding every
// tick to the same integer frame count accumulates a timing drift that shifts
// BPM changes, sample loops and volume/panning envelopes away from the music
// clock. The accurate mode below distributes the fractional remainder between
// the ticks using an integer phase accumulator, keeping the cumulative timing
// error below one device frame for a song of any length.
//
// The 44100 Hz mode deliberately keeps the historical fixed-length tick
// behavior so the previously produced 44100 Hz PCM output stays compatible.
type tickScheduler struct {
	sampleRate uint

	// legacyTickTiming is enabled for the sample rates whose output has to
	// remain identical to the pre-multi-rate player (44100 Hz). In this mode
	// every tick gets the same rounded frame count and no correction is done.
	legacyTickTiming bool

	// Fixed frame count of one tick, used in the legacy mode.
	legacyFrames uint

	// Integer phase accumulator used in the accurate mode.
	//
	// framesPerTickNumerator / framesPerTickDenominator is the exact
	// (fractional) frame count of one tick. phase holds the sub-frame
	// remainder carried over from the previously rendered ticks.
	phase                    uint
	framesPerTickNumerator   uint
	framesPerTickDenominator uint
}

// reset prepares the scheduler for playback at the given sample rate and BPM.
func (sc *tickScheduler) reset(sampleRate uint, bpm float64) {
	sc.sampleRate = sampleRate
	sc.legacyTickTiming = usesLegacyTickTiming(sampleRate)
	sc.setBPM(bpm)
}

// setBPM reconfigures the tick timing after a BPM change.
//
// The accumulated phase is restarted: a BPM change is a musical boundary, so
// no sub-frame remainder should be carried across the two timing domains.
func (sc *tickScheduler) setBPM(bpm float64) {
	if sc.legacyTickTiming {
		sc.legacyFrames = uint(math.Round(float64(sc.sampleRate) / (bpm * 0.4)))
		sc.phase = 0
		return
	}

	// ticksPerSecond = bpm * 0.4 = bpm*2/5, therefore
	// frames per tick = sampleRate / (bpm*2/5) = sampleRate*5 / (bpm*2).
	// BPM values are always integral (a config value or an 8-bit effect arg).
	bpmInt := uint(math.Round(bpm))
	sc.framesPerTickNumerator = sc.sampleRate * 5
	sc.framesPerTickDenominator = bpmInt * 2
	sc.phase = 0
}

// peekFrames returns the frame count of the tick that will be rendered next
// without advancing the scheduler. It never mutates the scheduler state, so it
// is safe to call before it is known whether the caller has enough buffer
// space to render the tick.
func (sc *tickScheduler) peekFrames() int {
	if sc.legacyTickTiming {
		return int(sc.legacyFrames)
	}
	return int((sc.phase + sc.framesPerTickNumerator) / sc.framesPerTickDenominator)
}

// commitFrames advances the scheduler by one rendered tick.
func (sc *tickScheduler) commitFrames() {
	if sc.legacyTickTiming {
		return
	}
	sc.phase = (sc.phase + sc.framesPerTickNumerator) % sc.framesPerTickDenominator
}

// nominalFrames returns the rounded frame count of a single tick. It is used
// for reporting and as a conservative buffer-size hint; actual accurate-mode
// ticks may be one frame shorter or longer than this value.
func (sc *tickScheduler) nominalFrames(bpm float64) int {
	return int(math.Round(float64(sc.sampleRate) / (bpm * 0.4)))
}

// maxFrames returns the largest frame count any single tick may occupy at the
// current BPM. In the accurate mode a tick is at most ceil(nominal) frames
// long; the legacy mode always produces exactly the rounded nominal size.
func (sc *tickScheduler) maxFrames() int {
	if sc.legacyTickTiming {
		return int(sc.legacyFrames)
	}
	// ceil(numerator / denominator)
	return int((sc.framesPerTickNumerator + sc.framesPerTickDenominator - 1) /
		sc.framesPerTickDenominator)
}

// usesLegacyTickTiming reports whether the sample rate keeps the historical
// fixed-length tick timing instead of the drift-free accurate timing.
func usesLegacyTickTiming(sampleRate uint) bool {
	return sampleRate == 44100
}
