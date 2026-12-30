package call

import (
	"context"
	"fmt"
	"sync"

	"github.com/gen2brain/malgo"
)

// MediaBackend abstracts the backend audio sink (for recvFromSipClient)
// and source (for sendToSipClient).
type MediaBackend interface {
	Send(ctx context.Context, data []byte) error
	Recv(ctx context.Context) ([]byte, error)
	Close() error
}

// ChannelBackend implements MediaBackend using an in-memory Go channel (loopback echo).
type ChannelBackend struct {
	ch chan []byte
}

// NewChannelBackend creates a ChannelBackend with the given buffer size.
func NewChannelBackend(bufSize int) *ChannelBackend {
	if bufSize <= 0 {
		bufSize = 100
	}
	return &ChannelBackend{
		ch: make(chan []byte, bufSize),
	}
}

func (b *ChannelBackend) Send(ctx context.Context, data []byte) error {
	select {
	case b.ch <- data:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

func (b *ChannelBackend) Recv(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case data := <-b.ch:
		return data, nil
	}
}

func (b *ChannelBackend) Close() error {
	return nil
}

// MalgoBackend implements MediaBackend using github.com/gen2brain/malgo
// to play received SIP audio to the speaker and capture audio from the microphone.
type MalgoBackend struct {
	mCtx   *malgo.AllocatedContext
	device *malgo.Device

	playCh chan []byte
	capCh  chan []byte

	mu      sync.Mutex
	playBuf []byte
	capBuf  []byte
	closed  bool
}

// NewMalgoBackend creates a duplex malgo audio device at the given sampleRate (e.g. 8000 or 16000)
// with 1 channel (mono) and 16-bit signed PCM (S16).
func NewMalgoBackend(sampleRate int) (*MalgoBackend, error) {
	if sampleRate <= 0 {
		sampleRate = 8000
	}
	mCtx, err := malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil, fmt.Errorf("malgo init context: %w", err)
	}

	b := &MalgoBackend{
		mCtx:   mCtx,
		playCh: make(chan []byte, 100),
		capCh:  make(chan []byte, 100),
	}

	// 20ms frame size in bytes (mono, 16-bit)
	frameBytes := (sampleRate / 50) * 2

	deviceConfig := malgo.DefaultDeviceConfig(malgo.Duplex)
	deviceConfig.Capture.Format = malgo.FormatS16
	deviceConfig.Capture.Channels = 1
	deviceConfig.Playback.Format = malgo.FormatS16
	deviceConfig.Playback.Channels = 1
	deviceConfig.SampleRate = uint32(sampleRate)
	deviceConfig.Alsa.NoMMap = 1

	callbacks := malgo.DeviceCallbacks{
		Data: func(pOutputSample, pInputSample []byte, framecount uint32) {
			// Playback: drain playCh into pOutputSample
			if len(pOutputSample) > 0 {
				b.mu.Lock()
				for len(b.playBuf) < len(pOutputSample) {
					select {
					case pkt := <-b.playCh:
						b.playBuf = append(b.playBuf, pkt...)
					default:
						goto fillOutput
					}
				}
			fillOutput:
				n := copy(pOutputSample, b.playBuf)
				b.playBuf = b.playBuf[n:]
				b.mu.Unlock()
				for i := n; i < len(pOutputSample); i++ {
					pOutputSample[i] = 0
				}
			}

			// Capture: accumulate pInputSample and emit 20ms frames to capCh
			if len(pInputSample) > 0 {
				b.mu.Lock()
				b.capBuf = append(b.capBuf, pInputSample...)
				for len(b.capBuf) >= frameBytes {
					frame := make([]byte, frameBytes)
					copy(frame, b.capBuf[:frameBytes])
					b.capBuf = b.capBuf[frameBytes:]
					select {
					case b.capCh <- frame:
					default:
					}
				}
				b.mu.Unlock()
			}
		},
	}

	device, err := malgo.InitDevice(mCtx.Context, deviceConfig, callbacks)
	if err != nil {
		_ = mCtx.Uninit()
		mCtx.Free()
		return nil, fmt.Errorf("malgo init device: %w", err)
	}
	if err := device.Start(); err != nil {
		device.Uninit()
		_ = mCtx.Uninit()
		mCtx.Free()
		return nil, fmt.Errorf("malgo start device: %w", err)
	}

	b.device = device
	return b, nil
}

func (b *MalgoBackend) Send(ctx context.Context, data []byte) error {
	select {
	case b.playCh <- data:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

func (b *MalgoBackend) Recv(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case data := <-b.capCh:
		return data, nil
	}
}

func (b *MalgoBackend) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.mu.Unlock()

	if b.device != nil {
		b.device.Uninit()
	}
	if b.mCtx != nil {
		_ = b.mCtx.Uninit()
		b.mCtx.Free()
	}
	return nil
}
