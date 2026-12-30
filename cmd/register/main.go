package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/emiago/sipgo"
	"github.com/qjw/demo-sip/pkg/csip"
)

func main() {
	const (
		listenAddr = "0.0.0.0:5060"
		realm      = "telcomx.tel.com"
		nonce      = "dcd98b7102dd2f0e8b11d0f600bfb0c093"
		username   = "user"
		password   = "123456"
	)

	ua, err := sipgo.NewUA(sipgo.WithUserAgent("sipgo-auth-server"))
	if err != nil {
		fmt.Printf("创建 UA 失败: %v\n", err)
		os.Exit(1)
	}
	defer ua.Close()

	srv, err := sipgo.NewServer(ua)
	if err != nil {
		fmt.Printf("创建 Server 失败: %v\n", err)
		os.Exit(1)
	}

	srv.OnRegister(csip.Authn(username, password, nonce, realm, nil))

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	fmt.Printf("[Server] 监听 udp://%s (realm=%s, user=%s)\n", listenAddr, realm, username)
	if err := srv.ListenAndServe(ctx, "udp", listenAddr); err != nil {
		fmt.Printf("[Server] 运行出错: %v\n", err)
		os.Exit(1)
	}
	fmt.Print("[Server] 已退出\n")
}
