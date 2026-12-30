package call

import (
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/godeps/opus"
	"github.com/gopxl/beep/v2"
	"github.com/zaf/g711"
)

// G.711 μ-law / A-law (PCMU / PCMA), Opus backend codec, and 8kHz ↔ 48kHz resampling utilities.

// FrontendCodec abstracts encoding/decoding between SIP RTP payloads and 8kHz linear PCM16.
type FrontendCodec interface {
	Name() string
	Rtpmap() string
	PayloadType() uint8
	FrameSize() int
	TimestampIncr(samples int) uint32
	SilencePayload() []byte
	Decode(payload []byte) []int16
	Encode(pcm []int16) []byte
}

// NewFrontendCodec creates a FrontendCodec for the given codec name ("PCMU", "PCMA", or "OPUS").
func NewFrontendCodec(name string) (FrontendCodec, error) {
	switch strings.ToUpper(name) {
	case "PCMU":
		return &PCMUCodec{}, nil
	case "PCMA":
		return &PCMACodec{}, nil
	case "", "OPUS":
		return NewOpusFrontendCodec(111)
	default:
		return nil, fmt.Errorf("unsupported frontend codec: %s", name)
	}
}

// PCMUCodec implements FrontendCodec for G.711 μ-law (PT=0).
type PCMUCodec struct{}

func (c *PCMUCodec) Name() string                     { return "PCMU" }
func (c *PCMUCodec) Rtpmap() string                   { return "PCMU/8000" }
func (c *PCMUCodec) PayloadType() uint8               { return 0 }
func (c *PCMUCodec) FrameSize() int                   { return 160 }
func (c *PCMUCodec) TimestampIncr(samples int) uint32 { return uint32(samples) }
func (c *PCMUCodec) SilencePayload() []byte {
	b := make([]byte, 160)
	for i := range b {
		b[i] = 0xFF
	}
	return b
}
func (c *PCMUCodec) Decode(data []byte) []int16 {
	return DecodePCMU(data)
}
func (c *PCMUCodec) Encode(pcm []int16) []byte {
	return EncodePCMU(pcm)
}

// PCMACodec implements FrontendCodec for G.711 A-law (PT=8).
type PCMACodec struct{}

func (c *PCMACodec) Name() string                     { return "PCMA" }
func (c *PCMACodec) Rtpmap() string                   { return "PCMA/8000" }
func (c *PCMACodec) PayloadType() uint8               { return 8 }
func (c *PCMACodec) FrameSize() int                   { return 160 }
func (c *PCMACodec) TimestampIncr(samples int) uint32 { return uint32(samples) }
func (c *PCMACodec) SilencePayload() []byte {
	b := make([]byte, 160)
	for i := range b {
		b[i] = 0xD5
	}
	return b
}
func (c *PCMACodec) Decode(data []byte) []int16 {
	pcm := make([]int16, len(data))
	for i, b := range data {
		pcm[i] = g711.DecodeAlawFrame(b)
	}
	return pcm
}
func (c *PCMACodec) Encode(pcm []int16) []byte {
	data := make([]byte, len(pcm))
	for i, s := range pcm {
		data[i] = g711.EncodeAlawFrame(s)
	}
	return data
}

// OpusFrontendCodec implements FrontendCodec for Opus (dynamic PT, 8kHz internal PCM16).
type OpusFrontendCodec struct {
	pt      uint8
	encoder *opus.Encoder
	decoder *opus.Decoder
}

// NewOpusFrontendCodec creates an OpusFrontendCodec with the given RTP payload type.
func NewOpusFrontendCodec(pt uint8) (*OpusFrontendCodec, error) {
	enc, err := opus.NewEncoder(8000, 1, opus.AppVoIP)
	if err != nil {
		return nil, err
	}
	if err := enc.SetBitrate(24000); err != nil {
		return nil, err
	}
	dec, err := opus.NewDecoder(8000, 1)
	if err != nil {
		return nil, err
	}
	return &OpusFrontendCodec{
		pt:      pt,
		encoder: enc,
		decoder: dec,
	}, nil
}

func (c *OpusFrontendCodec) SetPayloadType(pt uint8)          { c.pt = pt }
func (c *OpusFrontendCodec) Name() string                     { return "opus" }
func (c *OpusFrontendCodec) Rtpmap() string                   { return "opus/48000/2" }
func (c *OpusFrontendCodec) PayloadType() uint8               { return c.pt }
func (c *OpusFrontendCodec) FrameSize() int                   { return 160 }
func (c *OpusFrontendCodec) TimestampIncr(samples int) uint32 { return uint32(samples * 6) }
func (c *OpusFrontendCodec) SilencePayload() []byte {
	return c.Encode(make([]int16, 160))
}
func (c *OpusFrontendCodec) Decode(data []byte) []int16 {
	pcm := make([]int16, 160)
	n, err := c.decoder.Decode(data, pcm)
	if err != nil {
		return nil
	}
	return pcm[:n]
}
func (c *OpusFrontendCodec) Encode(pcm []int16) []byte {
	buf := make([]byte, 1024)
	n, err := c.encoder.Encode(pcm, buf)
	if err != nil {
		return nil
	}
	return buf[:n]
}

// BackendCodec abstracts encoding/decoding between 8kHz linear PCM16 and backend binary frames.
type BackendCodec interface {
	Decode(data []byte) ([]int16, error)
	Encode(pcm []int16) ([]byte, error)
}

// NewBackendCodec creates a BackendCodec for the given codec name:
// "PCM" / "PCM8" (default 8kHz 16-bit), "PCM16" (16kHz), "PCM32" (32kHz), "PCM48" (48kHz), or "OPUS".
func NewBackendCodec(name string) (BackendCodec, error) {
	switch strings.ToUpper(name) {
	case "", "PCM", "PCM8":
		return &PCMBackendCodec{sampleRate: 8000}, nil
	case "PCM16":
		return &PCMBackendCodec{sampleRate: 16000}, nil
	case "PCM32":
		return &PCMBackendCodec{sampleRate: 32000}, nil
	case "PCM48":
		return &PCMBackendCodec{sampleRate: 48000}, nil
	case "OPUS":
		return NewOpusBackendCodec()
	default:
		return nil, fmt.Errorf("unsupported backend codec: %s", name)
	}
}

// PCMBackendCodec implements BackendCodec using linear 16-bit little-endian PCM
// with optional resampling between 8kHz and 16kHz/32kHz/48kHz via beep/v2.
type PCMBackendCodec struct {
	sampleRate int
}

func (c *PCMBackendCodec) Encode(pcm8k []int16) ([]byte, error) {
	samples := pcm8k
	if c.sampleRate != 8000 {
		samples = resamplePCM16(pcm8k, 8000, c.sampleRate)
	}
	buf := make([]byte, len(samples)*2)
	for i, s := range samples {
		binary.LittleEndian.PutUint16(buf[i*2:], uint16(s))
	}
	return buf, nil
}

func (c *PCMBackendCodec) Decode(data []byte) ([]int16, error) {
	if len(data)%2 != 0 {
		return nil, fmt.Errorf("invalid PCM16 byte length: %d", len(data))
	}
	samples := make([]int16, len(data)/2)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(data[i*2:]))
	}
	if c.sampleRate != 8000 {
		return resamplePCM16(samples, c.sampleRate, 8000), nil
	}
	return samples, nil
}

type pcm16Streamer struct {
	samples []int16
	pos     int
}

func (s *pcm16Streamer) Stream(buf [][2]float64) (int, bool) {
	if s.pos >= len(s.samples) {
		return 0, false
	}
	n := 0
	for n < len(buf) && s.pos < len(s.samples) {
		v := float64(s.samples[s.pos]) / 32768.0
		buf[n][0] = v
		buf[n][1] = v
		s.pos++
		n++
	}
	return n, true
}

func (s *pcm16Streamer) Err() error { return nil }

func resamplePCM16(in []int16, fromRate, toRate int) []int16 {
	if len(in) == 0 || fromRate == toRate {
		return in
	}
	src := &pcm16Streamer{samples: in}
	resampler := beep.Resample(4, beep.SampleRate(fromRate), beep.SampleRate(toRate), src)

	outLen := (len(in)*toRate + fromRate - 1) / fromRate
	out := make([]int16, 0, outLen)
	buf := make([][2]float64, 512)
	for {
		n, ok := resampler.Stream(buf)
		for i := 0; i < n; i++ {
			v := buf[i][0] * 32767.0
			if v > 32767 {
				v = 32767
			} else if v < -32768 {
				v = -32768
			}
			out = append(out, int16(v))
		}
		if !ok {
			break
		}
	}
	return out
}

// OpusBackendCodec implements BackendCodec using Opus at 8kHz mono.
type OpusBackendCodec struct {
	encoder *opus.Encoder
	decoder *opus.Decoder
}

// NewOpusBackendCodec creates an OpusBackendCodec operating at 8kHz mono.
func NewOpusBackendCodec() (*OpusBackendCodec, error) {
	enc, err := opus.NewEncoder(8000, 1, opus.AppVoIP)
	if err != nil {
		return nil, err
	}
	if err := enc.SetBitrate(24000); err != nil {
		return nil, err
	}

	dec, err := opus.NewDecoder(8000, 1)
	if err != nil {
		return nil, err
	}

	return &OpusBackendCodec{
		encoder: enc,
		decoder: dec,
	}, nil
}

func (c *OpusBackendCodec) Encode(pcm []int16) ([]byte, error) {
	buf := make([]byte, 1024)
	n, err := c.encoder.Encode(pcm, buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

func (c *OpusBackendCodec) Decode(data []byte) ([]int16, error) {
	pcm := make([]int16, 160)
	n, err := c.decoder.Decode(data, pcm)
	if err != nil {
		return nil, err
	}
	return pcm[:n], nil
}

// DecodePCMU decodes G.711 μ-law bytes to PCM16 samples at 8kHz.
func DecodePCMU(data []byte) []int16 {
	pcm := make([]int16, len(data))
	for i, b := range data {
		pcm[i] = g711.DecodeUlawFrame(b)
	}
	return pcm
}

// EncodePCMU encodes PCM16 samples at 8kHz to G.711 μ-law bytes.
func EncodePCMU(pcm []int16) []byte {
	data := make([]byte, len(pcm))
	for i, s := range pcm {
		data[i] = g711.EncodeUlawFrame(s)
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
