package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
)

func freeUDPPort() (int, error) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}

	defer pc.Close()

	return pc.LocalAddr().(*net.UDPAddr).Port, nil
}

type testServerCtx struct {
	srv        *sipgo.Server
	serverPort int
	serverAddr string
	cancelSrv  context.CancelFunc
	srvDone    chan error
}

func (srv *testServerCtx) cancelAndWait(t *testing.T) {
	fmt.Print("[Test] 校验通过，正在关闭 Server...\n")
	srv.cancelSrv()
	select {
	case err := <-srv.srvDone:
		if err != nil {
			t.Fatalf("Server 退出异常: %v", err)
		}
		fmt.Print("[Test] 完成并退出\n")
	case <-time.After(3 * time.Second):
		t.Fatalf("Server 退出超时")
	}
}

func newTestSipServer(
	ctx context.Context,
	registerHandler sipgo.RequestHandler,
) (*testServerCtx, context.CancelFunc, error) {
	serverPort, err := freeUDPPort()
	if err != nil {
		return nil, nil, err
	}

	serverAddr := fmt.Sprintf("127.0.0.1:%d", serverPort)
	fmt.Printf("[Test] 分配服务端地址: udp://%s\n", serverAddr)

	srvUA, err := sipgo.NewUA(sipgo.WithUserAgent("test-auth-server"))
	if err != nil {
		return nil, nil, err
	}

	srv, err := sipgo.NewServer(srvUA)
	if err != nil {
		return nil, nil, err
	}

	if registerHandler != nil {
		srv.OnRegister(registerHandler)
	}

	srvCtx, cancelSrv := context.WithCancel(ctx)

	srvDone := make(chan error, 1)
	go func() {
		srvDone <- srv.ListenAndServe(srvCtx, "udp", serverAddr)
	}()

	deadline := time.Now().Add(2 * time.Second)
	for {
		conn, err := net.DialTimeout("udp", serverAddr, 50*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}

		if time.Now().After(deadline) {
			return nil, nil, errors.New("time.Now().After(deadline)")
		}

		time.Sleep(20 * time.Millisecond)
	}
	fmt.Print("[Server] 监听就绪\n")

	return &testServerCtx{
			srv:        srv,
			serverPort: serverPort,
			serverAddr: serverAddr,
			cancelSrv:  cancelSrv,
			srvDone:    srvDone,
		}, func() {
			cancelSrv()
			srvUA.Close()
		}, nil
}

func newTestSipClient(serverAddr string) (
	*sipgo.Client,
	func(req *sip.Request) (*sip.Response, error),
	context.CancelFunc,
	error,
) {
	cliUA, err := sipgo.NewUA(sipgo.WithUserAgent("test-auth-client"))
	if err != nil {
		return nil, nil, nil, err
	}

	client, err := sipgo.NewClient(cliUA, sipgo.WithClientAddr("127.0.0.1:0"))
	if err != nil {
		return nil, nil, nil, err
	}

	sendAndWait := func(req *sip.Request) (*sip.Response, error) {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		tx, err := client.TransactionRequest(ctx, req)
		if err != nil {
			return nil, err
		}

		defer tx.Terminate()

		for {
			select {
			case res := <-tx.Responses():
				if res.StatusCode >= 200 {
					return res, nil
				}
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}

	return client, sendAndWait, func() { cliUA.Close() }, nil
}
