package main

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/emiago/sipgo/sip"
)

func testOnRegister(t *testing.T, registerHits *atomic.Int32) func(req *sip.Request, tx sip.ServerTransaction) {
	return func(req *sip.Request, tx sip.ServerTransaction) {
		registerHits.Add(1)
		fmt.Printf("[Server] 收到 REGISTER, From=%s, Contact=%s, Expires=%s, Source=%s\n",
			req.From(), req.GetHeader("Contact"), req.GetHeader("Expires"), req.Source())

		res := sip.NewResponseFromRequest(req, 200, "OK", nil)
		if contact := req.GetHeader("Contact"); contact != nil {
			res.AppendHeader(contact)
		}
		if expires := req.GetHeader("Expires"); expires != nil {
			res.AppendHeader(expires)
		} else {
			res.AppendHeader(sip.NewHeader("Expires", "3600"))
		}

		if err := tx.Respond(res); err != nil {
			t.Errorf("回复 200 OK 失败: %v", err)
			return
		}
		fmt.Print("[Server] 已回复 200 OK\n")
	}
}

func TestSIPRegisterClientServer(t *testing.T) {
	ctx := context.Background()

	var registerHits atomic.Int32

	srv, closer, err := newTestSipServer(ctx, testOnRegister(t, &registerHits))
	if err != nil {
		t.Fatalf("创建 Server UA 失败: %v", err)
	}

	defer closer()

	_, sendAndWait, closer, err := newTestSipClient(srv.serverAddr)
	if err != nil {
		t.Fatalf("创建 Client UA 失败: %v", err)
	}

	defer closer()

	recipient := sip.Uri{
		Host: "127.0.0.1",
		Port: srv.serverPort,
	}
	req := sip.NewRequest(sip.REGISTER, recipient)
	req.SetTransport("UDP")
	req.AppendHeader(&sip.FromHeader{
		DisplayName: "alice",
		Address:     sip.Uri{User: "alice", Host: "127.0.0.1", Port: srv.serverPort},
		Params:      sip.NewParams(),
	})
	req.AppendHeader(&sip.ToHeader{
		Address: sip.Uri{User: "alice", Host: "127.0.0.1", Port: srv.serverPort},
	})
	req.AppendHeader(sip.NewHeader("Contact", "<sip:alice@127.0.0.1:5060>"))
	req.AppendHeader(sip.NewHeader("Expires", "600"))

	fmt.Printf("[Client] 发送 REGISTER 到 %s\n", srv.serverAddr)
	res1, err := sendAndWait(newRegisterRequestWithAuth(srv.serverPort, 1, ""))
	if err != nil || res1.StatusCode != 200 {
		t.Fatalf("期望 401，实际 %v %v", err, res1)
	}

	if registerHits.Load() != 1 {
		t.Fatalf("期望 Server 收到 1 次 REGISTER，实际为: %d", registerHits.Load())
	}

	srv.cancelAndWait(t)
}
