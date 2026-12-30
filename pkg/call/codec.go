package call

// G.711 μ-law (PCMU) codec and 8kHz ↔ 48kHz resampling utilities.

// ulaw2linear converts a single G.711 μ-law byte to a signed 16-bit PCM sample.
func ulaw2linear(u uint8) int16 {
	u = ^u
	t := int16(((u & 0x0f) << 3) + 0x84)
	t <<= (u & 0x70) >> 4
	if u&0x80 != 0 {
		return 0x84 - t
	}
	return t - 0x84
}

// linear2ulaw converts a signed 16-bit PCM sample to a G.711 μ-law byte.
func linear2ulaw(sample int16) uint8 {
	const bias = 0x84
	const clip = 32635

	sign := uint8(0)
	if sample < 0 {
		sign = 0x80
		sample = -sample
	}
	if sample > clip {
		sample = clip
	}
	sample += bias

	exp := 7
	expMask := int16(0x4000)
	for exp > 0 && (sample&expMask) == 0 {
		exp--
		expMask >>= 1
	}
	mantissa := (sample >> (uint(exp) + 3)) & 0x0f
	return ^(sign | uint8(exp<<4) | uint8(mantissa))
}

// DecodePCMU decodes G.711 μ-law bytes to PCM16 samples at 8kHz.
func DecodePCMU(data []byte) []int16 {
	pcm := make([]int16, len(data))
	for i, b := range data {
		pcm[i] = ulaw2linear(b)
	}
	return pcm
}

// EncodePCMU encodes PCM16 samples at 8kHz to G.711 μ-law bytes.
func EncodePCMU(pcm []int16) []byte {
	data := make([]byte, len(pcm))
	for i, s := range pcm {
		data[i] = linear2ulaw(s)
	}
	return data
}

// Upsample8to48 upsamples PCM from 8kHz to 48kHz using Catmull-Rom cubic
// interpolation (x6). This produces smooth, high-quality interpolation that
// preserves speech formants much better than linear interpolation.
func Upsample8to48(in []int16) []int16 {
	if len(in) == 0 {
		return nil
	}
	const ratio = 6
	out := make([]int16, len(in)*ratio)
	for i := 0; i < len(in); i++ {
		// Four control points for Catmull-Rom: p0, p1, p2, p3
		// We interpolate between p1 and p2.
		i0 := i - 1
		i1 := i
		i2 := i + 1
		i3 := i + 2
		if i0 < 0 {
			i0 = 0
		}
		if i2 >= len(in) {
			i2 = len(in) - 1
		}
		if i3 >= len(in) {
			i3 = len(in) - 1
		}
		p0 := float64(in[i0])
		p1 := float64(in[i1])
		p2 := float64(in[i2])
		p3 := float64(in[i3])

		for j := 0; j < ratio; j++ {
			t := float64(j) / float64(ratio)
			// Catmull-Rom spline formula
			s := 0.5 * ((2 * p1) +
				(-p0+p2)*t +
				(2*p0-5*p1+4*p2-p3)*t*t +
				(-p0+3*p1-3*p2+p3)*t*t*t)
			// Clamp
			if s > 32767 {
				s = 32767
			} else if s < -32768 {
				s = -32768
			}
			out[i*ratio+j] = int16(s)
		}
	}
	return out
}

// Downsample48to8 downsamples PCM from 48kHz to 8kHz. Applies a simple
// triangular (Bartlett) low-pass anti-aliasing filter over each group of 6
// samples before decimation to prevent aliasing.
func Downsample48to8(in []int16) []int16 {
	const ratio = 6
	n := len(in) / ratio
	out := make([]int16, n)
	// Triangular window weights: [1, 2, 3, 3, 2, 1], sum = 12
	for i := 0; i < n; i++ {
		base := i * ratio
		acc := int32(in[base])*1 +
			int32(in[base+1])*2 +
			int32(in[base+2])*3 +
			int32(in[base+3])*3 +
			int32(in[base+4])*2 +
			int32(in[base+5])*1
		out[i] = int16(acc / 12)
	}
	return out
}
