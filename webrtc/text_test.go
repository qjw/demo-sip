package webrtc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/webrtc/v4"
)

type iceTransportMode string

const (
	iceModeUDP iceTransportMode = "udp"
	iceModeTCP iceTransportMode = "tcp"
)

type webrtcPeer struct {
	pc *webrtc.PeerConnection
}

// newTransportAPI 根据指定传输协议（UDP/TCP）创建用于本地回环测试的 WebRTC API。
func newTransportAPI(mode iceTransportMode) (*webrtc.API, func(), error) {
	var se webrtc.SettingEngine
	se.SetIncludeLoopbackCandidate(true)

	cleanup := func() {}

	switch mode {
	case iceModeUDP:
		se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeUDP4})
	case iceModeTCP:
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, nil, fmt.Errorf("listen tcp: %w", err)
		}
		tcpMux := ice.NewTCPMuxDefault(ice.TCPMuxParams{Listener: ln})
		cleanup = func() {
			_ = tcpMux.Close()
			_ = ln.Close()
		}
		se.SetNetworkTypes([]webrtc.NetworkType{webrtc.NetworkTypeTCP4})
		se.SetICETCPMux(tcpMux)
	default:
		return nil, nil, fmt.Errorf("unsupported ice transport mode: %s", mode)
	}

	return webrtc.NewAPI(webrtc.WithSettingEngine(se)), cleanup, nil
}

// newPeerWithCancel 创建 PeerConnection，并返回关闭它的 CancelFunc。
func newPeerWithCancel(api *webrtc.API) (*webrtcPeer, context.CancelFunc, error) {
	pc, err := api.NewPeerConnection(webrtc.Configuration{})
	if err != nil {
		return nil, nil, fmt.Errorf("new peer connection: %w", err)
	}

	peer := &webrtcPeer{pc: pc}
	var once sync.Once
	cancel := func() {
		once.Do(func() {
			_ = pc.Close()
		})
	}
	return peer, cancel, nil
}

func waitICEGatheringComplete(pc *webrtc.PeerConnection) <-chan struct{} {
	done := make(chan struct{})
	if pc.ICEGatheringState() == webrtc.ICEGatheringStateComplete {
		close(done)
		return done
	}

	var once sync.Once
	pc.OnICEGatheringStateChange(func(state webrtc.ICEGatheringState) {
		if state == webrtc.ICEGatheringStateComplete {
			once.Do(func() { close(done) })
		}
	})
	return done
}

func waitDone(ctx context.Context, ch <-chan struct{}) error {
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func exchangeSDP(ctx context.Context, client, server *webrtcPeer) error {
	offer, err := client.pc.CreateOffer(nil)
	if err != nil {
		return err
	}

	clientICE := waitICEGatheringComplete(client.pc)
	if err := client.pc.SetLocalDescription(offer); err != nil {
		return err
	}
	if err := waitDone(ctx, clientICE); err != nil {
		return err
	}

	offerJSON, err := json.Marshal(*client.pc.LocalDescription())
	if err != nil {
		return err
	}
	var remoteOffer webrtc.SessionDescription
	if err := json.Unmarshal(offerJSON, &remoteOffer); err != nil {
		return err
	}
	if err := server.pc.SetRemoteDescription(remoteOffer); err != nil {
		return err
	}

	answer, err := server.pc.CreateAnswer(nil)
	if err != nil {
		return err
	}

	serverICE := waitICEGatheringComplete(server.pc)
	if err := server.pc.SetLocalDescription(answer); err != nil {
		return err
	}
	if err := waitDone(ctx, serverICE); err != nil {
		return err
	}

	answerJSON, err := json.Marshal(*server.pc.LocalDescription())
	if err != nil {
		return err
	}
	var remoteAnswer webrtc.SessionDescription
	if err := json.Unmarshal(answerJSON, &remoteAnswer); err != nil {
		return err
	}
	return client.pc.SetRemoteDescription(remoteAnswer)
}

func waitChannelOpen(ctx context.Context, dc *webrtc.DataChannel) error {
	if dc.ReadyState() == webrtc.DataChannelStateOpen {
		return nil
	}

	openCh := make(chan struct{})
	var once sync.Once
	dc.OnOpen(func() {
		once.Do(func() { close(openCh) })
	})
	return waitDone(ctx, openCh)
}

func TestWebRTCDataChannel_UDPAndTCP(t *testing.T) {
	cases := []struct {
		name string
		mode iceTransportMode
	}{
		{name: "ice-udp", mode: iceModeUDP},
		{name: "ice-tcp", mode: iceModeTCP},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancelCtx := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancelCtx()

			clientAPI, cleanupClientAPI, err := newTransportAPI(tc.mode)
			if err != nil {
				t.Fatalf("newTransportAPI(client) failed: %v", err)
			}
			defer cleanupClientAPI()

			serverAPI, cleanupServerAPI, err := newTransportAPI(tc.mode)
			if err != nil {
				t.Fatalf("newTransportAPI(server) failed: %v", err)
			}
			defer cleanupServerAPI()

			client, cancelClient, err := newPeerWithCancel(clientAPI)
			if err != nil {
				t.Fatalf("newPeerWithCancel(client) failed: %v", err)
			}
			defer cancelClient()

			server, cancelServer, err := newPeerWithCancel(serverAPI)
			if err != nil {
				t.Fatalf("newPeerWithCancel(server) failed: %v", err)
			}
			defer cancelServer()

			receivedCh := make(chan string, 1)
			server.pc.OnDataChannel(func(dc *webrtc.DataChannel) {
				dc.OnMessage(func(msg webrtc.DataChannelMessage) {
					if msg.IsString {
						select {
						case receivedCh <- string(msg.Data):
						default:
						}
					}
				})
			})

			dc, err := client.pc.CreateDataChannel("chat", nil)
			if err != nil {
				t.Fatalf("CreateDataChannel failed: %v", err)
			}

			if err := exchangeSDP(ctx, client, server); err != nil {
				t.Fatalf("exchangeSDP failed: %v", err)
			}
			if err := waitChannelOpen(ctx, dc); err != nil {
				t.Fatalf("waitChannelOpen failed: %v", err)
			}

			const want = "hello over webrtc"
			if err := dc.SendText(want); err != nil {
				t.Fatalf("SendText failed: %v", err)
			}

			select {
			case got := <-receivedCh:
				if got != want {
					t.Fatalf("got %q, want %q", got, want)
				}
			case <-ctx.Done():
				t.Fatal(errors.New("timed out waiting for text message"))
			}
		})
	}
}
