package webrtc_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	rnnoise "github.com/VoiceBlender/rnnoise-go"
	"github.com/VoiceBlender/rnnoise-go/model"
	"github.com/qjw/demo-sip/pkg/call"
)

const (
	// 文件级降噪开关：true 开启 RNNoise 降噪，false 直通麦克风到扬声器
	enableRNNoise = true

	rnnoiseSampleRate = 48000
)

func calcInt16RMS(samples []int16) float64 {
	if len(samples) == 0 {
		return 0
	}
	var sum float64
	for _, s := range samples {
		v := float64(s) / 32768.0
		sum += v * v
	}
	return math.Sqrt(sum / float64(len(samples)))
}

func rnnoiseBytesToInt16LE(b []byte) []int16 {
	n := len(b) / 2
	out := make([]int16, n)
	for i := 0; i < n; i++ {
		out[i] = int16(binary.LittleEndian.Uint16(b[i*2 : i*2+2]))
	}
	return out
}

func rnnoiseInt16LEToBytes(src []int16) []byte {
	out := make([]byte, len(src)*2)
	for i, v := range src {
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(v))
	}
	return out
}

// TestRNNoise_LiveMicSpeaker 直接通过 MalgoBackend 采集麦克风 ->（可选）RNNoise 降噪 -> 扬声器播放。
func TestRNNoise_LiveMicSpeaker(t *testing.T) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	backend, err := call.NewMalgoBackend(rnnoiseSampleRate)
	if err != nil {
		t.Skipf("NewMalgoBackend unavailable: %v", err)
	}
	defer func() { _ = backend.Close() }()

	var ns *rnnoise.Denoiser
	frameSize := rnnoiseSampleRate / 100 // 480 (10ms)
	if enableRNNoise {
		ns, err = rnnoise.New(rnnoise.Options{
			SampleRate: rnnoiseSampleRate,
			Model:      model.MustLoad(),
		})
		if err != nil {
			t.Fatalf("rnnoise.New failed: %v", err)
		}
		frameSize = ns.FrameSize()
	}
	fmt.Printf("[LiveRNNoise] enableRNNoise=%v frameSize=%d\n", enableRNNoise, frameSize)

	var (
		inRMSBits  atomic.Uint64
		outRMSBits atomic.Uint64
		frames     atomic.Uint64
	)

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		var accum []int16
		inFrame := make([]int16, frameSize)
		outFrame := make([]int16, frameSize)

		for {
			raw, recvErr := backend.Recv(ctx)
			if recvErr != nil {
				return
			}
			samples := rnnoiseBytesToInt16LE(raw)
			if len(samples) == 0 {
				continue
			}
			inRMSBits.Store(math.Float64bits(calcInt16RMS(samples)))

			if !enableRNNoise || ns == nil {
				outRMSBits.Store(math.Float64bits(calcInt16RMS(samples)))
				_ = backend.Send(ctx, raw)
				frames.Add(1)
				continue
			}

			accum = append(accum, samples...)
			var playOut []int16
			for len(accum) >= frameSize {
				copy(inFrame, accum[:frameSize])
				accum = accum[frameSize:]

				if _, procErr := ns.ProcessInt16(outFrame, inFrame); procErr != nil {
					continue
				}
				playOut = append(playOut, outFrame...)
				frames.Add(1)
			}

			if len(playOut) > 0 {
				outRMSBits.Store(math.Float64bits(calcInt16RMS(playOut)))
				_ = backend.Send(ctx, rnnoiseInt16LEToBytes(playOut))
			}
		}
	}()

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			<-doneCh
			return
		case <-ticker.C:
			fmt.Printf("[rnnoise-live] frames=%d inRMS=%.4f outRMS=%.4f\n",
				frames.Swap(0),
				math.Float64frombits(inRMSBits.Load()),
				math.Float64frombits(outRMSBits.Load()),
			)
		}
	}
}
