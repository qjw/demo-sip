package call

import (
	"context"
	"log"
	"net"
	"sync"
	"time"

	"github.com/godeps/opus"
	"github.com/pion/rtp"
)

const (
	// G.711 PCMU at 8kHz, 20ms frame = 160 samples = 160 bytes
	pcmuFrameSize = 160
	// Opus RTP timestamp increment per 20ms frame (WebRTC Opus clock is always 48kHz)
	opusRTPTimestampIncr = 960
)

// Bridge handles bidirectional audio between a SIP RTP stream (G.711 PCMU @ 8kHz)
// and a StreamCoreAI WebRTC connection (Opus). The Opus encoder/decoder operate
// at 8kHz to match the SIP audio natively — Opus's internal SILK codec handles
// narrowband speech optimally without external resampling.
type Bridge struct {
	ctx    context.Context
	cancel context.CancelFunc

	// SIP side
	rtpConn    *net.UDPConn
	remoteAddr *net.UDPAddr

	// Opus codecs
	opusEncoder *opus.Encoder
	opusDecoder *opus.Decoder

	// RTP state for SIP→StreamCoreAI direction
	vaSeqNum    uint16
	vaTimestamp uint32

	// RTP state for StreamCoreAI→SIP direction
	sipSeqNum    uint16
	sipTimestamp uint32

	// Echo channel for loopback testing (SIP→SIP)
	echoCh chan *rtp.Packet

	mu sync.Mutex
}

// NewBridge creates a bridge between a SIP RTP connection and a StreamCoreAI WebRTC connection.
func NewBridge(
	ctx context.Context,
	rtpConn *net.UDPConn,
	remoteAddr *net.UDPAddr,
) (*Bridge, error) {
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

	bCtx, cancel := context.WithCancel(ctx)

	return &Bridge{
		ctx:         bCtx,
		cancel:      cancel,
		rtpConn:     rtpConn,
		remoteAddr:  remoteAddr,
		opusEncoder: enc,
		opusDecoder: dec,
		echoCh:      make(chan *rtp.Packet, 100),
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

	// PCMU silence = 0xFF (digital silence in μ-law)
	silencePayload := make([]byte, pcmuFrameSize)
	for i := range silencePayload {
		silencePayload[i] = 0xFF
	}

	log.Printf("[bridge] sending %d initial silence frames to %s", 10, addr)
	for i := 0; i < 10; i++ {
		b.sipSeqNum++
		b.sipTimestamp += uint32(pcmuFrameSize)
		pkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    0, // PCMU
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

// Stop cancels the bridge context.
func (b *Bridge) Stop() {
	b.cancel()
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

		// Decode G.711 μ-law to PCM16 at 8kHz
		pcm8k := DecodePCMU(pkt.Payload)
		sampleBuf = append(sampleBuf, pcm8k...)

		// Process in 20ms frames (160 samples at 8kHz)
		for len(sampleBuf) >= pcmuFrameSize {
			frame8k := sampleBuf[:pcmuFrameSize]
			sampleBuf = sampleBuf[pcmuFrameSize:]

			// Encode 8kHz PCM directly to Opus (no resampling needed —
			// Opus SILK handles narrowband natively)
			opusBuf := make([]byte, 1024)
			n, err := b.opusEncoder.Encode(frame8k, opusBuf)
			if err != nil {
				log.Printf("[bridge] Opus encode error: %v", err)
				continue
			}

			// Write Opus RTP to StreamCoreAI
			// (timestamp uses 48kHz clock per WebRTC Opus convention)
			b.vaSeqNum++
			b.vaTimestamp += uint32(opusRTPTimestampIncr)
			rtpPkt := &rtp.Packet{
				Header: rtp.Header{
					Version:        2,
					PayloadType:    111,
					SequenceNumber: b.vaSeqNum,
					Timestamp:      b.vaTimestamp,
					SSRC:           0xDEADBEEF,
				},
				Payload: opusBuf[:n],
			}

			select {
			case b.echoCh <- rtpPkt:
			case <-b.ctx.Done():
				return
			default:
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

	pcm8k := make([]int16, pcmuFrameSize)
	var vaReadCount, sipWriteCount int

	for {
		var pkt *rtp.Packet
		select {
		case <-b.ctx.Done():
			return
		case pkt = <-b.echoCh:
		}

		vaReadCount++
		if vaReadCount == 1 {
			log.Printf("[bridge] VA→SIP: first packet from echoCh, %d bytes", len(pkt.Payload))
		} else if vaReadCount%500 == 0 {
			log.Printf("[bridge] VA→SIP: %d packets received, %d RTP packets sent to SIP", vaReadCount, sipWriteCount)
		}

		// Decode Opus to PCM16 at 8kHz (Opus handles internal downsampling)
		nSamples, err := b.opusDecoder.Decode(pkt.Payload, pcm8k)
		if err != nil {
			log.Printf("[bridge] Opus decode error: %v", err)
			continue
		}

		// Encode to G.711 μ-law (already at 8kHz, no resampling needed)
		pcmuData := EncodePCMU(pcm8k[:nSamples])

		// Send RTP to SIP peer
		b.sipSeqNum++
		b.sipTimestamp += uint32(nSamples)
		sipPkt := &rtp.Packet{
			Header: rtp.Header{
				Version:        2,
				PayloadType:    0, // PCMU
				SequenceNumber: b.sipSeqNum,
				Timestamp:      b.sipTimestamp,
				SSRC:           0xCAFEBABE,
			},
			Payload: pcmuData,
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
