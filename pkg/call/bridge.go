package call

import (
	"context"
	"log"
	"net"
	"sync"
	"time"

	"github.com/pion/rtp"
)

// Bridge handles bidirectional audio between a SIP RTP stream (via FrontendCodec)
// and a backend stream (via BackendCodec).
type Bridge struct {
	ctx    context.Context
	cancel context.CancelFunc

	// SIP side
	rtpConn    *net.UDPConn
	remoteAddr *net.UDPAddr

	// Codecs
	frontend FrontendCodec
	backend  BackendCodec

	// RTP state for SIP→Backend direction
	vaSeqNum    uint16
	vaTimestamp uint32

	// RTP state for Backend→SIP direction
	sipSeqNum    uint16
	sipTimestamp uint32

	// Media backend (channel loopback or malgo audio device)
	mediaBackend MediaBackend

	mu sync.Mutex
}

// NewBridge creates a bridge between a SIP RTP connection and a backend codec.
func NewBridge(
	ctx context.Context,
	rtpConn *net.UDPConn,
	remoteAddr *net.UDPAddr,
	frontend FrontendCodec,
	backend BackendCodec,
	mediaBackend ...MediaBackend,
) (*Bridge, error) {
	if frontend == nil || backend == nil {
		panic("frontend == nil || backend == nil")
	}

	var mb MediaBackend
	if len(mediaBackend) > 0 && mediaBackend[0] != nil {
		mb = mediaBackend[0]
	} else {
		mb = NewChannelBackend(100)
	}

	bCtx, cancel := context.WithCancel(ctx)

	return &Bridge{
		ctx:          bCtx,
		cancel:       cancel,
		rtpConn:      rtpConn,
		remoteAddr:   remoteAddr,
		frontend:     frontend,
		backend:      backend,
		mediaBackend: mb,
	}, nil
}

// Start launches the two bridging goroutines and blocks until the context is cancelled.
func (b *Bridge) Start() {
	// Send initial silence RTP to Asterisk to kickstart media flow.
	// Without this, native_rtp bridge won't forward anything and the SIP
	// client won't know where to send RTP back.
	b.sendInitialSilence()

	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		b.recvFromSipClient()
	}()

	go func() {
		defer wg.Done()
		b.sendToSipClient()
	}()

	wg.Wait()
}

// sendInitialSilence sends a burst of silence RTP (PCMU) packets to the SIP
// remote address. This primes Asterisk's native_rtp bridge so it begins
// forwarding media to the SIP client, breaking the deadlock where both sides
// wait for the other to send first.
func (b *Bridge) sendInitialSilence() {
	b.mu.Lock()
	addr := b.remoteAddr
	b.mu.Unlock()
	if addr == nil {
		return
	}

	frameSize := b.frontend.FrameSize()
	silencePayload := b.frontend.SilencePayload()

	log.Printf("[bridge] sending %d initial silence frames (%s) to %s", 10, b.frontend.Name(), addr)
	for i := 0; i < 10; i++ {
		b.sipSeqNum++
		b.sipTimestamp += b.frontend.TimestampIncr(frameSize)
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    b.frontend.PayloadType(),
				SequenceNumber: b.sipSeqNum,
				Timestamp:      b.sipTimestamp,
				SSRC:           0xCAFEBABE,
			},
			Payload: silencePayload,
		}
		raw, err := pkt.Marshal()
		if err != nil {
			continue
		}
		b.rtpConn.WriteToUDP(raw, addr)
		time.Sleep(20 * time.Millisecond)
	}
}

// Stop cancels the bridge context and closes the media backend.
func (b *Bridge) Stop() {
	b.cancel()
	if b.mediaBackend != nil {
		_ = b.mediaBackend.Close()
	}
}

// SetRemoteAddr updates the SIP peer's RTP address (e.g. after re-INVITE).
func (b *Bridge) SetRemoteAddr(addr *net.UDPAddr) {
	b.mu.Lock()
	b.remoteAddr = addr
	b.mu.Unlock()
}

// recvFromSipClient reads G.711 PCMU RTP from the SIP peer, transcodes to Opus,
// and writes the result to the StreamCoreAI WebRTC local track.
func (b *Bridge) recvFromSipClient() {
	buf := make([]byte, 1500)
	// Accumulate 8kHz samples when SIP sends smaller frames
	var sampleBuf []int16
	var rtpReadCount, opusWriteCount int

	for {
		select {
		case <-b.ctx.Done():
			return
		default:
		}

		b.rtpConn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
		n, from, err := b.rtpConn.ReadFromUDP(buf)
		if err != nil {
			if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
				continue
			}
			if b.ctx.Err() == nil {
				log.Printf("[bridge] SIP RTP read error: %v", err)
			}
			return
		}

		pkt := &rtp.Packet{}
		if err := pkt.Unmarshal(buf[:n]); err != nil {
			continue
		}

		rtpReadCount++
		if rtpReadCount == 1 {
			log.Printf("[bridge] SIP→VA: first RTP packet from %s, payload=%d bytes, PT=%d", from, len(pkt.Payload), pkt.PayloadType)
		} else if rtpReadCount%500 == 0 {
			log.Printf("[bridge] SIP→VA: %d RTP packets received, %d Opus frames sent", rtpReadCount, opusWriteCount)
		}

		// Decode frontend RTP payload to PCM16 at 8kHz
		pcm8k := b.frontend.Decode(pkt.Payload)
		sampleBuf = append(sampleBuf, pcm8k...)

		// Process in 20ms frames
		frameSize := b.frontend.FrameSize()
		for len(sampleBuf) >= frameSize {
			frame8k := sampleBuf[:frameSize]
			sampleBuf = sampleBuf[frameSize:]

			// Encode 8kHz PCM to backend binary format
			backendData, err := b.backend.Encode(frame8k)
			if err != nil {
				log.Printf("[bridge] backend encode error: %v", err)
				continue
			}

			if err := b.mediaBackend.Send(b.ctx, backendData); err != nil {
				return
			}

			opusWriteCount++
		}
	}
}

// sendToSipClient reads Opus RTP from the StreamCoreAI remote track, transcodes
// to G.711 PCMU, and sends as RTP to the SIP peer.
func (b *Bridge) sendToSipClient() {
	log.Println("[bridge] VA→SIP: waiting for remote track...")
	// Wait for the remote track to arrive
	// var remoteTrack *webrtc.TrackRemote
	// select {
	// case remoteTrack = <-b.remoteTrackCh:
	// 	log.Printf("[bridge] VA→SIP: remote track received, codec=%s", remoteTrack.Codec().MimeType)
	// case <-b.ctx.Done():
	// 	log.Println("[bridge] VA→SIP: context cancelled while waiting for remote track")
	// 	return
	// }

	var vaReadCount, sipWriteCount int

	for {
		data, err := b.mediaBackend.Recv(b.ctx)
		if err != nil {
			return
		}

		vaReadCount++
		if vaReadCount == 1 {
			log.Printf("[bridge] VA→SIP: first packet from echoCh, %d bytes", len(data))
		} else if vaReadCount%500 == 0 {
			log.Printf("[bridge] VA→SIP: %d packets received, %d RTP packets sent to SIP", vaReadCount, sipWriteCount)
		}

		// Decode backend binary data to PCM16 at 8kHz
		pcm8k, err := b.backend.Decode(data)
		if err != nil {
			log.Printf("[bridge] backend decode error: %v", err)
			continue
		}

		// Encode to frontend SIP format
		sipPayload := b.frontend.Encode(pcm8k)

		// Send RTP to SIP peer
		b.sipSeqNum++
		b.sipTimestamp += b.frontend.TimestampIncr(len(pcm8k))
		sipPkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    b.frontend.PayloadType(),
				SequenceNumber: b.sipSeqNum,
				Timestamp:      b.sipTimestamp,
				SSRC:           0xCAFEBABE,
			},
			Payload: sipPayload,
		}

		raw, err := sipPkt.Marshal()
		if err != nil {
			log.Printf("[bridge] RTP marshal error: %v", err)
			continue
		}

		b.mu.Lock()
		addr := b.remoteAddr
		b.mu.Unlock()

		if addr != nil {
			if _, err := b.rtpConn.WriteToUDP(raw, addr); err != nil {
				if b.ctx.Err() == nil {
					log.Printf("[bridge] SIP RTP write error: %v", err)
				}
				return
			}
			sipWriteCount++
		}
	}
}
