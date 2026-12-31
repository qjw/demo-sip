package webrtc_test

import (
	"context"
	"testing"
	"time"

	"github.com/pion/webrtc/v4"
)

func TestHelloWorld_Echo(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	api := webrtc.NewAPI()

	client, cancelClient, err := newPeerWithCancel(api)
	if err != nil {
		t.Fatalf("newPeerWithCancel(client) failed: %v", err)
	}
	defer cancelClient()

	server, cancelServer, err := newPeerWithCancel(api)
	if err != nil {
		t.Fatalf("newPeerWithCancel(server) failed: %v", err)
	}
	defer cancelServer()

	server.pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if msg.IsString {
				_ = dc.SendText(string(msg.Data))
			}
		})
	})

	dc, err := client.pc.CreateDataChannel("chat", nil)
	if err != nil {
		t.Fatalf("CreateDataChannel failed: %v", err)
	}

	echoCh := make(chan string, 1)
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		if msg.IsString {
			select {
			case echoCh <- string(msg.Data):
			default:
			}
		}
	})

	if err := exchangeSDP(ctx, client, server); err != nil {
		t.Fatalf("exchangeSDP failed: %v", err)
	}
	if err := waitChannelOpen(ctx, dc); err != nil {
		t.Fatalf("waitChannelOpen failed: %v", err)
	}

	const want = "hello world"
	if err := dc.SendText(want); err != nil {
		t.Fatalf("SendText failed: %v", err)
	}

	select {
	case got := <-echoCh:
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for echo message: %v", ctx.Err())
	}
}

func TestHelloWorld_Echo2(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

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

	serverPC.OnDataChannel(func(dc *webrtc.DataChannel) {
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if msg.IsString {
				_ = dc.SendText(string(msg.Data))
			}
		})
	})

	dc, err := clientPC.CreateDataChannel("chat", nil)
	if err != nil {
		t.Fatalf("CreateDataChannel failed: %v", err)
	}

	echoCh := make(chan string, 1)
	dc.OnMessage(func(msg webrtc.DataChannelMessage) {
		if msg.IsString {
			select {
			case echoCh <- string(msg.Data):
			default:
			}
		}
	})

	if err := exchangeSDP(ctx, &webrtcPeer{pc: clientPC}, &webrtcPeer{pc: serverPC}); err != nil {
		t.Fatalf("exchangeSDP failed: %v", err)
	}
	if err := waitChannelOpen(ctx, dc); err != nil {
		t.Fatalf("waitChannelOpen failed: %v", err)
	}

	const want = "hello world"
	if err := dc.SendText(want); err != nil {
		t.Fatalf("SendText failed: %v", err)
	}

	select {
	case got := <-echoCh:
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for echo message: %v", ctx.Err())
	}
}

func TestHelloWorld_Echo3(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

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

	serverPC.OnDataChannel(func(dc *webrtc.DataChannel) {
		label := dc.Label()
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if msg.IsString {
				_ = dc.SendText(label + ": " + string(msg.Data))
			}
		})
	})

	channels := []struct {
		label string
		msg   string
	}{
		{label: "chat1", msg: "hello 1"},
		{label: "chat2", msg: "hello 2"},
	}

	type dcItem struct {
		label  string
		msg    string
		dc     *webrtc.DataChannel
		echoCh chan string
	}
	items := make([]dcItem, 0, len(channels))
	for _, c := range channels {
		dc, err := clientPC.CreateDataChannel(c.label, nil)
		if err != nil {
			t.Fatalf("CreateDataChannel(%s) failed: %v", c.label, err)
		}
		echoCh := make(chan string, 1)
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if msg.IsString {
				select {
				case echoCh <- string(msg.Data):
				default:
				}
			}
		})
		items = append(items, dcItem{label: c.label, msg: c.msg, dc: dc, echoCh: echoCh})
	}

	if err := exchangeSDP(ctx, &webrtcPeer{pc: clientPC}, &webrtcPeer{pc: serverPC}); err != nil {
		t.Fatalf("exchangeSDP failed: %v", err)
	}
	for _, item := range items {
		if err := waitChannelOpen(ctx, item.dc); err != nil {
			t.Fatalf("waitChannelOpen(%s) failed: %v", item.label, err)
		}
		if err := item.dc.SendText(item.msg); err != nil {
			t.Fatalf("SendText(%s) failed: %v", item.label, err)
		}
	}

	for _, item := range items {
		want := item.label + ": " + item.msg
		select {
		case got := <-item.echoCh:
			if got != want {
				t.Fatalf("channel %s got %q, want %q", item.label, got, want)
			}
		case <-ctx.Done():
			t.Fatalf("channel %s timed out waiting for echo: %v", item.label, ctx.Err())
		}
	}
}
