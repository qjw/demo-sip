package webrtc_test

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/GetStream/goaec3"
	"github.com/godeps/opus"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/qjw/demo-sip/pkg/call"
)

const (
	voiceSampleRate      = 48000
	voiceChannels        = 1
	aecFrameSamples      = voiceSampleRate / 100 // 10ms = 480 samples
	opusFrameSamples     = voiceSampleRate / 50  // 20ms = 960 samples
	opusFrameBytes       = opusFrameSamples * 2  // 16-bit PCM
	opusFrameDuration    = 20 * time.Millisecond
	renderAlignFrames    = 6  // 6 * 10ms = 60ms
	maxRenderQueueFrames = 50 // 500ms 上限，避免延迟失控

	// 先 false 排除麦克风/扬声器/WebRTC 链路；确认有声音后再改 true
	enableAEC3 = true
)

func bytesToInt16LE(b []byte) []int16 {
	n := len(b) / 2
	out := make([]int16, n)
	for i := 0; i < n; i++ {
		out[i] = int16(binary.LittleEndian.Uint16(b[i*2 : i*2+2]))
	}
	return out
}

func int16LEToBytes(src []int16) []byte {
	out := make([]byte, len(src)*2)
	for i, v := range src {
		binary.LittleEndian.PutUint16(out[i*2:i*2+2], uint16(v))
	}
	return out
}

func calcRMS16(samples []int16) float64 {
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

func float32SliceToInt16(src []float32) []int16 {
	out := make([]int16, len(src))
	for i, v := range src {
		if v > 1 {
			v = 1
		} else if v < -1 {
			v = -1
		}
		out[i] = int16(v * 32767.0)
	}
	return out
}

func TestVoiceEcho_AEC3(t *testing.T) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 1. 直接复用 backend.go 的 16-bit MalgoBackend
	backend, err := call.NewMalgoBackend(voiceSampleRate)
	if err != nil {
		t.Skipf("NewMalgoBackend unavailable: %v", err)
	}
	defer func() { _ = backend.Close() }()

	// 2. 按需初始化 AEC3
	var aec *goaec3.EchoCanceller
	if enableAEC3 {
		aec, err = goaec3.New(goaec3.DefaultConfig(), voiceSampleRate, voiceChannels, voiceChannels)
		if err != nil {
			t.Fatalf("goaec3.New failed: %v", err)
		}
	}
	fmt.Printf("[TestVoiceEcho] mode: enableAEC3=%v (16-bit PCM via MalgoBackend)\n", enableAEC3)

	// 3. Opus 编解码器（16-bit int16）
	enc, err := opus.NewEncoder(voiceSampleRate, voiceChannels, opus.AppVoIP)
	if err != nil {
		t.Fatalf("opus.NewEncoder failed: %v", err)
	}
	dec, err := opus.NewDecoder(voiceSampleRate, voiceChannels)
	if err != nil {
		t.Fatalf("opus.NewDecoder failed: %v", err)
	}

	// 4. WebRTC PeerConnection
	clientPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("NewPeerConnection(client) failed: %v", err)
	}
	defer func() { _ = clientPC.Close() }()

	serverPC, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		t.Fatalf("NewPeerConnection(server) failed: %v", err)
	}
	defer func() { _ = serverPC.Close() }()

	clientPC.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		fmt.Printf("[clientPC] state=%s\n", s.String())
	})
	serverPC.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
		fmt.Printf("[serverPC] state=%s\n", s.String())
	})

	opusCap := webrtc.RTPCodecCapability{
		MimeType:    webrtc.MimeTypeOpus,
		ClockRate:   voiceSampleRate,
		Channels:    2,
		SDPFmtpLine: "minptime=10;useinbandfec=1",
	}

	clientTrack, err := webrtc.NewTrackLocalStaticSample(opusCap, "audio", "mic")
	if err != nil {
		t.Fatalf("NewTrackLocalStaticSample(client) failed: %v", err)
	}
	if _, err := clientPC.AddTrack(clientTrack); err != nil {
		t.Fatalf("clientPC.AddTrack failed: %v", err)
	}

	serverEchoTrack, err := webrtc.NewTrackLocalStaticSample(opusCap, "audio", "echo")
	if err != nil {
		t.Fatalf("NewTrackLocalStaticSample(server) failed: %v", err)
	}
	if _, err := serverPC.AddTrack(serverEchoTrack); err != nil {
		t.Fatalf("serverPC.AddTrack failed: %v", err)
	}

	var (
		txPkts      atomic.Uint64
		srvRxPkts   atomic.Uint64
		cliRxPkts   atomic.Uint64
		capRMSBits  atomic.Uint64
		playRMSBits atomic.Uint64
	)

	// 共享给 AEC3 的远端参考信号队列（10ms float32 帧）
	var (
		renderMu    sync.Mutex
		renderQueue [][]float32
		renderAccum []float32
	)

	// 服务端收到 RTP 直接 echo
	serverPC.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		for {
			pkt, _, readErr := remote.ReadRTP()
			if readErr != nil {
				return
			}
			srvRxPkts.Add(1)
			_ = serverEchoTrack.WriteSample(media.Sample{
				Data:     pkt.Payload,
				Duration: opusFrameDuration,
			})
		}
	})

	// 客户端收到 echo 后解码 -> 写入 MalgoBackend 扬声器，并同步送入 AEC3 参考队列
	clientPC.OnTrack(func(remote *webrtc.TrackRemote, _ *webrtc.RTPReceiver) {
		pcm := make([]int16, opusFrameSamples)
		for {
			pkt, _, readErr := remote.ReadRTP()
			if readErr != nil {
				return
			}
			cliRxPkts.Add(1)
			n, decErr := dec.Decode(pkt.Payload, pcm)
			if decErr != nil || n == 0 {
				continue
			}
			playRMSBits.Store(math.Float64bits(calcRMS16(pcm[:n])))
			_ = backend.Send(ctx, int16LEToBytes(pcm[:n]))

			if enableAEC3 {
				renderMu.Lock()
				for i := 0; i < n; i++ {
					renderAccum = append(renderAccum, float32(pcm[i])/32768.0)
				}
				for len(renderAccum) >= aecFrameSamples {
					frame := make([]float32, aecFrameSamples)
					copy(frame, renderAccum[:aecFrameSamples])
					renderAccum = renderAccum[aecFrameSamples:]
					renderQueue = append(renderQueue, frame)
					if len(renderQueue) > maxRenderQueueFrames {
						renderQueue = renderQueue[1:]
					}
				}
				renderMu.Unlock()
			}
		}
	})

	if err := exchangeSDP(ctx, &webrtcPeer{pc: clientPC}, &webrtcPeer{pc: serverPC}); err != nil {
		t.Fatalf("exchangeSDP failed: %v", err)
	}

	// 5. 采集循环：从 MalgoBackend 读 16-bit PCM -> (可选 AEC3) -> Opus -> WebRTC
	go func() {
		var capAccum []int16
		opusBuf := make([]byte, 1024)

		for {
			raw, recvErr := backend.Recv(ctx)
			if recvErr != nil {
				return
			}
			samples := bytesToInt16LE(raw)
			capRMSBits.Store(math.Float64bits(calcRMS16(samples)))

			if !enableAEC3 || aec == nil {
				capAccum = append(capAccum, samples...)
				for len(capAccum) >= opusFrameSamples {
					frame := capAccum[:opusFrameSamples]
					capAccum = capAccum[opusFrameSamples:]
					n, encErr := enc.Encode(frame, opusBuf)
					if encErr == nil && n > 0 {
						_ = clientTrack.WriteSample(media.Sample{
							Data:     append([]byte(nil), opusBuf[:n]...),
							Duration: opusFrameDuration,
						})
						txPkts.Add(1)
					}
				}
				continue
			}

			// 开启 AEC3 时按 10ms 对齐处理
			capAccum = append(capAccum, samples...)
			var outPCM []int16
			for len(capAccum) >= aecFrameSamples {
				frame16 := capAccum[:aecFrameSamples]
				capAccum = capAccum[aecFrameSamples:]

				capF32 := make([]float32, aecFrameSamples)
				for i, v := range frame16 {
					capF32[i] = float32(v) / 32768.0
				}

				refF32 := make([]float32, aecFrameSamples)
				renderMu.Lock()
				if len(renderQueue) > renderAlignFrames {
					refF32 = renderQueue[0]
					renderQueue = renderQueue[1:]
				}
				renderMu.Unlock()

				_ = aec.AnalyzeRender([][]float32{refF32})
				capSlice := [][]float32{capF32}
				_ = aec.ProcessCapture(capSlice)

				outPCM = append(outPCM, float32SliceToInt16(capSlice[0])...)
			}
			for len(outPCM) >= opusFrameSamples {
				frame := outPCM[:opusFrameSamples]
				outPCM = outPCM[opusFrameSamples:]
				n, encErr := enc.Encode(frame, opusBuf)
				if encErr == nil && n > 0 {
					_ = clientTrack.WriteSample(media.Sample{
						Data:     append([]byte(nil), opusBuf[:n]...),
						Duration: opusFrameDuration,
					})
					txPkts.Add(1)
				}
			}
		}
	}()

	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			renderMu.Lock()
			qLen := len(renderQueue)
			renderMu.Unlock()

			fmt.Printf("[stats] qLen=%d capRMS=%.4f playRMS=%.4f tx=%d srvRx=%d cliRx=%d\n",
				qLen,
				math.Float64frombits(capRMSBits.Load()),
				math.Float64frombits(playRMSBits.Load()),
				txPkts.Swap(0), srvRxPkts.Swap(0), cliRxPkts.Swap(0),
			)
		}
	}
}

// TestVoiceEcho_LocalAEC3 不走 WebRTC：麦克风采集 -> (可选) AEC3 处理 -> 扬声器播放。
func TestVoiceEcho_LocalAEC3(t *testing.T) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	backend, err := call.NewMalgoBackend(voiceSampleRate)
	if err != nil {
		t.Skipf("NewMalgoBackend unavailable: %v", err)
	}
	defer func() { _ = backend.Close() }()

	var aec *goaec3.EchoCanceller
	if enableAEC3 {
		aec, err = goaec3.New(goaec3.DefaultConfig(), voiceSampleRate, voiceChannels, voiceChannels)
		if err != nil {
			t.Fatalf("goaec3.New failed: %v", err)
		}
	}
	fmt.Printf("[LocalAEC3] enableAEC3=%v\n", enableAEC3)

	var (
		capRMSBits  atomic.Uint64
		playRMSBits atomic.Uint64
		framesCount atomic.Uint64
	)

	var (
		renderMu    sync.Mutex
		renderQueue [][]float32
		renderAccum []float32
		capAccum    []int16
	)

	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		for {
			raw, recvErr := backend.Recv(ctx)
			if recvErr != nil {
				return
			}
			micSamples := bytesToInt16LE(raw)
			if len(micSamples) == 0 {
				continue
			}
			capRMSBits.Store(math.Float64bits(calcRMS16(micSamples)))

			if !enableAEC3 || aec == nil {
				playRMSBits.Store(math.Float64bits(calcRMS16(micSamples)))
				_ = backend.Send(ctx, int16LEToBytes(micSamples))
				framesCount.Add(1)
				continue
			}

			capAccum = append(capAccum, micSamples...)
			var outSamples []int16

			for len(capAccum) >= aecFrameSamples {
				frame16 := capAccum[:aecFrameSamples]
				capAccum = capAccum[aecFrameSamples:]

				capF32 := make([]float32, aecFrameSamples)
				for i, v := range frame16 {
					capF32[i] = float32(v) / 32768.0
				}

				// 使用上一轮实际送入扬声器的参考帧做对齐，避免用未处理/错位帧导致自激
				refF32 := make([]float32, aecFrameSamples)
				renderMu.Lock()
				if len(renderQueue) > renderAlignFrames {
					refF32 = renderQueue[0]
					renderQueue = renderQueue[1:]
				}
				renderMu.Unlock()

				_ = aec.AnalyzeRender([][]float32{refF32})
				capSlice := [][]float32{capF32}
				_ = aec.ProcessCapture(capSlice)

				processed16 := float32SliceToInt16(capSlice[0])
				outSamples = append(outSamples, processed16...)

				renderMu.Lock()
				for _, v := range processed16 {
					renderAccum = append(renderAccum, float32(v)/32768.0)
				}
				for len(renderAccum) >= aecFrameSamples {
					frame := make([]float32, aecFrameSamples)
					copy(frame, renderAccum[:aecFrameSamples])
					renderAccum = renderAccum[aecFrameSamples:]
					renderQueue = append(renderQueue, frame)
					if len(renderQueue) > maxRenderQueueFrames {
						renderQueue = renderQueue[1:]
					}
				}
				renderMu.Unlock()

				framesCount.Add(1)
			}

			if len(outSamples) > 0 {
				playRMSBits.Store(math.Float64bits(calcRMS16(outSamples)))
				_ = backend.Send(ctx, int16LEToBytes(outSamples))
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
			fmt.Printf("[local-stats] frames=%d capRMS=%.4f playRMS=%.4f\n",
				framesCount.Swap(0),
				math.Float64frombits(capRMSBits.Load()),
				math.Float64frombits(playRMSBits.Load()),
			)
		}
	}
}
