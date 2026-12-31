package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/qjw/demo-sip/pkg/call"
)

type sdpPayload struct {
	SDP string `json:"sdp"`
}

func main() {
	addr := flag.String("addr", ":8080", "HTTP signaling listen address")
	flag.Parse()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	mux := http.NewServeMux()
	mux.HandleFunc("/offer", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		var req sdpPayload
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid json: "+err.Error(), http.StatusBadRequest)
			return
		}

		answerSDP, err := handleOffer(ctx, req.SDP)
		if err != nil {
			log.Printf("[webrtc-srv] handle offer error: %v", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sdpPayload{SDP: answerSDP})
	})

	srv := &http.Server{
		Addr:    *addr,
		Handler: mux,
	}

	go func() {
		<-ctx.Done()
		_ = srv.Shutdown(context.Background())
	}()

	log.Printf("[webrtc-srv] listening on %s (POST /offer)", *addr)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("[webrtc-srv] server error: %v", err)
	}
}

func handleOffer(parentCtx context.Context, offerSDP string) (string, error) {
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return "", err
	}

	opusCodec, err := call.NewOpusBackendCodec()
	if err != nil {
		_ = pc.Close()
		return "", err
	}

	audioDev, err := call.NewMalgoBackend(8000)
	if err != nil {
		_ = pc.Close()
		return "", err
	}

	localTrack, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus},
		"audio",
		"webrtc-server",
	)
	if err != nil {
		_ = audioDev.Close()
		_ = pc.Close()
		return "", err
	}

	if _, err := pc.AddTrack(localTrack); err != nil {
		_ = audioDev.Close()
		_ = pc.Close()
		return "", err
	}

	connCtx, connCancel := context.WithCancel(parentCtx)

	pc.OnConnectionStateChange(func(state webrtc.PeerConnectionState) {
		log.Printf("[webrtc-srv] connection state: %s", state.String())
		if state == webrtc.PeerConnectionStateFailed ||
			state == webrtc.PeerConnectionStateClosed ||
			state == webrtc.PeerConnectionStateDisconnected {
			connCancel()
			_ = audioDev.Close()
			_ = pc.Close()
		}
	})

	// Receive Opus from WebRTC client -> decode -> play on speaker
	pc.OnTrack(func(track *webrtc.TrackRemote, receiver *webrtc.RTPReceiver) {
		log.Printf("[webrtc-srv] incoming track: %s", track.Codec().MimeType)
		for {
			pkt, _, readErr := track.ReadRTP()
			if readErr != nil {
				return
			}
			pcm8k, decErr := opusCodec.Decode(pkt.Payload)
			if decErr != nil {
				continue
			}
			pcmBytes := make([]byte, len(pcm8k)*2)
			for i, s := range pcm8k {
				binary.LittleEndian.PutUint16(pcmBytes[i*2:], uint16(s))
			}
			if err := audioDev.Send(connCtx, pcmBytes); err != nil {
				return
			}
		}
	})

	// Capture from microphone -> encode Opus -> send to WebRTC client
	go func() {
		for {
			pcmBytes, recErr := audioDev.Recv(connCtx)
			if recErr != nil {
				return
			}
			if len(pcmBytes)%2 != 0 {
				continue
			}
			pcm8k := make([]int16, len(pcmBytes)/2)
			for i := range pcm8k {
				pcm8k[i] = int16(binary.LittleEndian.Uint16(pcmBytes[i*2:]))
			}
			opusData, encErr := opusCodec.Encode(pcm8k)
			if encErr != nil {
				continue
			}
			if writeErr := localTrack.WriteSample(media.Sample{
				Data:     opusData,
				Duration: 20 * time.Millisecond,
			}); writeErr != nil {
				return
			}
		}
	}()

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{
		Type: webrtc.SDPTypeOffer,
		SDP:  offerSDP,
	}); err != nil {
		connCancel()
		_ = audioDev.Close()
		_ = pc.Close()
		return "", err
	}

	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		connCancel()
		_ = audioDev.Close()
		_ = pc.Close()
		return "", err
	}

	gatherComplete := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		connCancel()
		_ = audioDev.Close()
		_ = pc.Close()
		return "", err
	}
	<-gatherComplete

	return pc.LocalDescription().SDP, nil
}
