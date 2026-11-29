package xm

import (
	"errors"
	"io"
)

var (
	errStemChannelCount = errors.New("stems count doesn't match the module channel count")
	errStemBufferSmall  = errors.New("stem buffer is smaller than a single tick")
	errInvalidChannelID = errors.New("invalid channel ID")
)

// NumChannels returns the number of XM channels in the loaded module.
func (s *Stream) NumChannels() int {
	return len(s.channels)
}

// SetChannelMuted mutes or unmutes a single XM channel.
//
// A muted channel renders zero PCM into its stem and contributes nothing
// to the mixed output, but its playback state (note, sample position,
// panning, envelopes and effects) keeps advancing together with all the
// other channels. Therefore muting one channel never affects the other
// channels and unmuting it restores a perfectly aligned playback.
//
// The mute state is preserved by Rewind and by song loops.
func (s *Stream) SetChannelMuted(channelID int, muted bool) error {
	if channelID < 0 || channelID >= len(s.muted) {
		return errInvalidChannelID
	}
	s.muted[channelID] = muted
	return nil
}

// IsChannelMuted reports whether the given channel is muted.
// See SetChannelMuted for more details.
func (s *Stream) IsChannelMuted(channelID int) bool {
	if channelID < 0 || channelID >= len(s.muted) {
		return false
	}
	return s.muted[channelID]
}

// ReadStems renders the next PCM chunk while splitting it into per-channel
// stereo stems.
//
// All stems share one pattern/tick advancement with the mixed output:
// for every rendered tick the stream position, pattern, row and tick move
// exactly as they do during Read. Every stem keeps the full channel state:
// its note, panning, envelopes and effects. The mixed output is written
// into mix (it may be nil if only the stems are needed) and each channel
// stem is written into the corresponding stems entry (nil entries skipped).
//
// The buffers use the same format as Read: 16-bit signed little endian
// stereo PCM, and every non-nil buffer must fit at least one tick
// (see StreamInfo.BytesPerTick). As many whole ticks as fit are rendered;
// the number of stems must match the module channel count, see NumChannels.
//
// When no channel is muted, the mix buffer is frame-by-frame identical to
// the bytes produced by Read on the same playback positions, including
// integer truncation and wrapping behavior. Muted channels produce zero
// stem bytes and are excluded from the mix without affecting any state.
//
// The returned n is the number of bytes written to every buffer.
// When the song reaches its end, io.EOF is returned, unless looping is enabled.
func (s *Stream) ReadStems(mix []byte, stems [][]byte) (int, error) {
	if len(stems) != len(s.channels) {
		return 0, errStemChannelCount
	}
	if mix != nil && len(mix) < s.bytesPerTick {
		return 0, errStemBufferSmall
	}
	for _, b := range stems {
		if b != nil && len(b) < s.bytesPerTick {
			return 0, errStemBufferSmall
		}
	}

	stemTicks := make([][]byte, len(stems))

	written := 0
	eof := false

	for s.stemBuffersHaveRoom(mix, stems, written) {
		if !s.nextTick() {
			eof = true
			break
		}

		var mixTick []byte
		if mix != nil {
			mixTick = mix[written : written+s.bytesPerTick]
		}
		for i, b := range stems {
			if b == nil {
				stemTicks[i] = nil
				continue
			}
			// Inactive channels don't write anything, so the tick region
			// has to be zeroed to keep the stem gap-free.
			tick := b[written : written+s.bytesPerTick]
			clear(tick)
			stemTicks[i] = tick
		}

		s.readTickStems(mixTick, stemTicks)
		written += s.bytesPerTick
	}

	s.bytePos += written

	if eof {
		if s.settings.loop {
			s.Rewind()
			return written, nil
		}
		return written, io.EOF
	}
	return written, nil
}

func (s *Stream) stemBuffersHaveRoom(mix []byte, stems [][]byte, written int) bool {
	if mix != nil && written+s.bytesPerTick > len(mix) {
		return false
	}
	for _, b := range stems {
		if b != nil && written+s.bytesPerTick > len(b) {
			return false
		}
	}
	return true
}

// readTickStems is a stem-aware variant of readTick.
//
// Keep the arithmetic here in sync with readTick: the same per-channel
// calls happen in the same order so every channel state (sample offset,
// ramp frame, computed volume slide) advances identically. The only
// difference is that each channel sample is also written into its own
// stem buffer and muted channels are excluded from the mix.
func (s *Stream) readTickStems(mix []byte, stems [][]byte) {
	n := s.bytesPerTick

	const (
		rampBytes  = 2 * 2 * numRampPoints
		volumeRamp = 1.0 / 180.0
	)

	for i := 0; i < rampBytes; i += 4 {
		left := int16(0)
		right := int16(0)

		for _, ch := range s.activeChannels {
			v := float64(ch.NextSample())
			if ch.rampFrame < uint(len(ch.rampSamples)) {
				v = lerp(ch.rampSamples[ch.rampFrame], v, float64(ch.rampFrame)/float64(len(ch.rampSamples)))
			}
			chLeft := int16(v * ch.computedVolume[0])
			chRight := int16(v * ch.computedVolume[1])
			ch.rampFrame++
			ch.computedVolume[0] = slideTowards(ch.computedVolume[0], ch.targetVolume[0], volumeRamp)
			ch.computedVolume[1] = slideTowards(ch.computedVolume[1], ch.targetVolume[1], volumeRamp)

			if !s.muted[ch.id] {
				left += chLeft
				right += chRight
				if stems[ch.id] != nil {
					putPCM(stems[ch.id][i:], uint16(chLeft), uint16(chRight))
				}
			}
		}

		if mix != nil {
			putPCM(mix[i:], uint16(left), uint16(right))
		}
	}

	for i := rampBytes; i < n; i += 4 {
		left := int16(0)
		right := int16(0)

		for _, ch := range s.activeChannels {
			v := float64(ch.NextSample())
			chLeft := int16(v * ch.computedVolume[0])
			chRight := int16(v * ch.computedVolume[1])

			if !s.muted[ch.id] {
				left += chLeft
				right += chRight
				if stems[ch.id] != nil {
					putPCM(stems[ch.id][i:], uint16(chLeft), uint16(chRight))
				}
			}
		}

		if mix != nil {
			putPCM(mix[i:], uint16(left), uint16(right))
		}
	}
}

// ChannelStem is an io.Reader-like view over a single channel stem.
//
// It is intended for solo auditioning of an XM channel: every Read advances
// the underlying stream once and returns that channel's stem bytes.
// For a synchronized multi-channel export use Stream.ReadStems instead,
// since two ChannelStem readers bound to the same stream would each advance
// the shared playback position and therefore could not stay aligned.
type ChannelStem struct {
	s         *Stream
	channelID int

	// stems has one entry per module channel, as required by ReadStems,
	// but only the bound channel's entry points at scratch.
	stems   [][]byte
	scratch []byte
}

// NewChannelStem creates a solo reader for the given channel.
func (s *Stream) NewChannelStem(channelID int) (*ChannelStem, error) {
	if channelID < 0 || channelID >= len(s.channels) {
		return nil, errInvalidChannelID
	}
	stem := &ChannelStem{
		s:         s,
		channelID: channelID,
		stems:     make([][]byte, len(s.channels)),
	}
	return stem, nil
}

// ChannelID returns the XM channel this stem is bound to.
func (stem *ChannelStem) ChannelID() int {
	return stem.channelID
}

// Read fills b with the next stereo PCM bytes of this channel stem.
// It shares the stream advancement with the underlying Stream, so the
// returned bytes are synchronized with the song position.
func (stem *ChannelStem) Read(b []byte) (int, error) {
	if len(b) < stem.s.bytesPerTick {
		return 0, errStemBufferSmall
	}

	if cap(stem.scratch) < len(b) {
		stem.scratch = make([]byte, len(b))
	}
	stem.scratch = stem.scratch[:len(b)]
	stem.stems[stem.channelID] = stem.scratch

	n, err := stem.s.ReadStems(nil, stem.stems)
	if n != 0 {
		copy(b[:n], stem.scratch[:n])
	}
	return n, err
}
