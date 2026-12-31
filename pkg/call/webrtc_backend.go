package call

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

// WebRTCBackend implements MediaBackend by streaming Opus audio to/from
// a remote WebRTC server over a PeerConnection.
type WebRTCBackend struct {
	pc         *webrtc.PeerConnection
	localTrack *webrtc.TrackLocalStaticSample
	recvCh     chan []byte

	mu     sync.Mutex
	closed bool
}

type webrtcSDP struct {
	SDP string `json:"sdp"`
}

// NewWebRTCBackend connects to the WebRTC signaling endpoint (e.g. http://127.0.0.1:8080/offer)
// and establishes an Opus audio PeerConnection.
func NewWebRTCBackend(offerURL string) (*WebRTCBackend, error) {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, fmt.Errorf("webrtc new peer connection: %w", err)
	}

	localTrack, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus},
		"audio",
		"sip-bridge",
	)
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("webrtc new local track: %w", err)
	}

	if _, err := pc.AddTrack(localTrack); err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("webrtc add track: %w", err)
	}

	b := &WebRTCBackend{
		pc:         pc,
		localTrack: localTrack,
		recvCh:     make(chan []byte, 100),
	}

	pc.OnTrack(func(track *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
		log.Printf("[webrtc-backend] incoming remote track: %s", track.Codec().MimeType)
		for {
			pkt, _, readErr := track.ReadRTP()
			if readErr != nil {
				return
			}
			select {
			case b.recvCh <- pkt.Payload:
			default:
			}
		}
	})

	offer, err := pc.CreateOffer(nil)
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("webrtc create offer: %w", err)
	}

	gatherComplete := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(offer); err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("webrtc set local description: %w", err)
	}
	<-gatherComplete

	reqBody, err := json.Marshal(webrtcSDP{SDP: pc.LocalDescription().SDP})
	if err != nil {
		_ = pc.Close()
		return nil, err
	}

	resp, err := http.Post(offerURL, "application/json", bytes.NewReader(reqBody))
	if err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("webrtc signaling post: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		_ = pc.Close()
		return nil, fmt.Errorf("webrtc signaling status %d: %s", resp.StatusCode, string(body))
	}

	var ans webrtcSDP
	if err := json.NewDecoder(resp.Body).Decode(&ans); err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("webrtc decode answer: %w", err)
	}

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeAnswer,
		SDP:  ans.SDP,
	}); err != nil {
		_ = pc.Close()
		return nil, fmt.Errorf("webrtc set remote description: %w", err)
	}

	return b, nil
}

func (b *WebRTCBackend) Send(ctx context.Context, data []byte) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return b.localTrack.WriteSample(media.Sample{
		Data:     data,
		Duration: 20 * time.Millisecond,
	})
}

func (b *WebRTCBackend) Recv(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case data := <-b.recvCh:
		return data, nil
	}
}

func (b *WebRTCBackend) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	b.mu.Unlock()
	return b.pc.Close()
}
