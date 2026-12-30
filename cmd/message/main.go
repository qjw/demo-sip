package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/qjw/demo-sip/pkg/csip"
)

const (
	baiduImageURL   = "https://www.baidu.com/img/PCtm_d9c8750bed0b3c7d089fa7d55720d6cf.png"
	baiduImageName  = "PCtm_d9c8750bed0b3c7d089fa7d55720d6cf.png"
	baiduImageBytes = 65536 // 若未提前 HEAD 探测真实大小，可填占位值或启动时 HEAD 获取
)

func main() {
	const (
		listenIP   = "0.0.0.0"
		listenPort = 5060
		realm      = "telcomx.tel.com"
		nonce      = "dcd98b7102dd2f0e8b11d0f600bfb0c093"
		username   = "user"
		password   = "123456"
		uaName     = "sipgo-auth-echo-server"
	)

	listenAddr := net.JoinHostPort(listenIP, strconv.Itoa(listenPort))

	ua, err := sipgo.NewUA(sipgo.WithUserAgent(uaName))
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

	client, err := sipgo.NewClient(ua, sipgo.WithClientAddr(listenAddr))
	if err != nil {
		fmt.Printf("创建 Client 失败: %v\n", err)
		os.Exit(1)
	}

	reg := csip.NewContactManager()
	srv.OnRegister(csip.Authn(
		username, password, nonce, realm,
		func(req *sip.Request) error {
			return reg.HandleRegisterReq(req)
		},
	))

	srv.OnMessage(func(req *sip.Request, tx sip.ServerTransaction) {
		body := strings.TrimSpace(string(req.Body()))
		rawBody := req.Body()
		fromHdr := req.From()
		toHdr := req.To()

		// 2. 所有外部合法 MESSAGE 先回 200 OK，彻底止住 Linphone 重传
		if err := tx.Respond(sip.NewResponseFromRequest(req, 200, "OK", nil)); err != nil {
			fmt.Printf("[MESSAGE] 回复 200 OK 失败: %v\n", err)
			return
		}

		// 3. 控制包 / 压缩回执 / 正在输入：已回 200 OK，但只记录不发 Echo
		ct, ce := "", ""
		if h := req.GetHeader("Content-Type"); h != nil {
			ct = strings.ToLower(h.Value())
		}

		if h := req.GetHeader("Content-Encoding"); h != nil {
			ce = strings.ToLower(h.Value())
		}

		if strings.Contains(ct, "im-iscomposing") ||
			strings.Contains(body, "<iscomposing") ||
			strings.Contains(body, "<isComposing") {
			fmt.Printf("[MESSAGE] 已回 200 OK，跳过正在输入状态 from=%s\n", req.Source())
			return
		}

		if strings.Contains(ct, "imdn+xml") || strings.Contains(ce, "deflate") {
			fmt.Printf(
				"[MESSAGE] 送达/已读/处理回执 200 OK，跳过 IMDN/压缩控制包 from=%s ct=%q ce=%q len=%d\n",
				req.Source(), ct, ce, len(rawBody),
			)
			return
		}

		if !strings.Contains(ct, "text/plain") {
			fmt.Printf("[MESSAGE] 已回 200 OK，跳过非纯文本 Content-Type=%q from=%s\n", ct, req.Source())
			return
		}

		if mf := req.MaxForwards(); mf != nil && mf.Val() <= 1 {
			return
		}

		log.Printf(
			"[MESSAGE] 收到 from=%s (%s) to=%s (%s) body=%q",
			fromHdr.Address.String(), req.Source(),
			toHdr.Address.String(), req.Destination(),
			body,
		)

		// 不管发给谁， 都原路送回去
		dstAddr, ok := reg.LatestAddr(fromHdr.Address.String())
		if !ok {
			dstAddr = req.Source()
		}

		host, port, ok := csip.ParseHostPort(dstAddr)
		if !ok {
			fmt.Printf("[MESSAGE] 无法解析目标地址 %q，跳过 Echo\n", dstAddr)
			return
		}

		targetURI := sip.Uri{
			User: fromHdr.Address.User,
			Host: host,
			Port: port,
		}

		fromParams := sip.NewParams()
		fromParams.Add("tag", fmt.Sprintf("srv-%d", time.Now().UnixNano()))

		echoReq := sip.NewRequest(sip.MESSAGE, targetURI)
		echoReq.SetTransport("UDP")
		echoReq.AppendHeader(&sip.FromHeader{
			DisplayName: "Server",
			Address:     toHdr.Address,
			Params:      fromParams,
		})
		echoReq.AppendHeader(&sip.ToHeader{
			Address: fromHdr.Address,
		})
		echoReq.SetTransport("UDP")

		switch body {
		case "image", "图片":
			xmlBody := csip.BuildRCSFileXML(
				baiduImageURL,
				baiduImageName,
				"image/png",
				baiduImageBytes,
				time.Now().Add(7*24*time.Hour),
			)

			echoReq.AppendHeader(sip.NewHeader("Content-Type", "application/vnd.gsma.rcs-ft-http+xml"))
			echoReq.SetBody([]byte(xmlBody))
		default:
			echoReq.AppendHeader(sip.NewHeader("Content-Type", "text/plain; charset=utf-8"))
			echoReq.SetBody([]byte("我收到: " + body))
		}

		go func() {
			sendCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			echoTx, err := client.TransactionRequest(sendCtx, echoReq)
			if err != nil {
				fmt.Printf("[MESSAGE] 发送 Echo 失败: %v\n", err)
				return
			}
			defer echoTx.Terminate()

			for {
				select {
				case res := <-echoTx.Responses():
					if res.StatusCode >= 200 {
						fmt.Printf("[MESSAGE] Echo 响应: %d %s\n", res.StatusCode, res.Reason)
						return
					}
				case <-sendCtx.Done():
					fmt.Printf("[MESSAGE] 等待 Echo 响应超时: %v\n", sendCtx.Err())
					return
				}
			}
		}()
	})

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	fmt.Printf("[Server] 启动 udp://%s (realm=%s, user=%s)\n", listenAddr, realm, username)
	if err := srv.ListenAndServe(ctx, "udp", listenAddr); err != nil {
		fmt.Printf("[Server] 运行出错: %v\n", err)
		os.Exit(1)
	}
	fmt.Print("[Server] 已退出\n")
}
