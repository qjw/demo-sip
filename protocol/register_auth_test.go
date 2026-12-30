package main

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"
)

func newRegisterRequestWithAuth(serverPort int, cseq uint32, authHeader string) *sip.Request {
	const domain = "telcomx.tel.com"
	recipient := sip.Uri{Host: "127.0.0.1", Port: serverPort}
	req := sip.NewRequest(sip.REGISTER, recipient)
	req.SetTransport("UDP")
	if cseqHdr := req.CSeq(); cseqHdr != nil {
		cseqHdr.SeqNo = cseq
	}
	req.AppendHeader(&sip.FromHeader{
		DisplayName: "tom",
		Address:     sip.Uri{User: "tom", Host: domain},
		Params:      sip.NewParams(),
	})
	req.AppendHeader(&sip.ToHeader{
		Address: sip.Uri{User: "tom", Host: domain},
	})
	req.AppendHeader(sip.NewHeader("Contact", "<sip:tom@127.0.0.1:5060>"))
	req.AppendHeader(sip.NewHeader("Expires", "600"))
	if authHeader != "" {
		req.AppendHeader(sip.NewHeader("Authorization", authHeader))
	}
	return req
}

func testOnRegister2(
	registerHits *atomic.Int32,
	username, password, nonce, realm string,
) func(req *sip.Request, tx sip.ServerTransaction) {
	return func(req *sip.Request, tx sip.ServerTransaction) {
		hit := registerHits.Add(1)
		authHdr := req.GetHeader("Authorization")
		fmt.Printf("[Server] 第 %d 次收到 REGISTER, hasAuth=%v\n", hit, authHdr != nil)

		if authHdr == nil {
			res := sip.NewResponseFromRequest(req, 401, "Unauthorized", nil)
			chal := &digest.Challenge{
				Realm:     realm,
				Nonce:     nonce,
				Algorithm: "MD5",
			}
			res.AppendHeader(sip.NewHeader("WWW-Authenticate", chal.String()))
			_ = tx.Respond(res)
			fmt.Print("[Server] 返回 401 Unauthorized\n")
			return
		}

		cred, err := digest.ParseCredentials(authHdr.Value())
		if err != nil {
			fmt.Printf("[Server] 解析 Authorization 失败: %v\n", err)
			_ = tx.Respond(sip.NewResponseFromRequest(req, 401, "Unauthorized", nil))
			return
		}

		// 用同一套 digest 库按服务端已知密码算期望凭证进行比对
		expectedCred, err := digest.Digest(
			&digest.Challenge{
				Realm:     realm,
				Nonce:     nonce,
				Algorithm: cred.Algorithm,
				QOP: func() []string {
					if cred.QOP == "" {
						return nil
					}
					return []string{cred.QOP}
				}(),
			},
			digest.Options{
				Method:   "REGISTER",
				URI:      cred.URI,
				Username: username,
				Password: password,
				Count:    cred.Nc,
				Cnonce:   cred.Cnonce,
			},
		)
		if err != nil || cred.Username != username || cred.Realm != realm || cred.Nonce != nonce || cred.Response != expectedCred.Response {
			fmt.Print("[Server] 鉴权失败，返回 401\n")
			_ = tx.Respond(sip.NewResponseFromRequest(req, 401, "Unauthorized", nil))
			return
		}

		res := sip.NewResponseFromRequest(req, 200, "OK", nil)
		if contact := req.GetHeader("Contact"); contact != nil {
			res.AppendHeader(contact)
		}
		res.AppendHeader(sip.NewHeader("Expires", "600"))
		_ = tx.Respond(res)
		fmt.Print("[Server] 鉴权通过，返回 200 OK\n")
	}
}

func TestSIPRegisterDigestAuthWithLib(t *testing.T) {
	const (
		realm    = "telcomx.tel.com"
		nonce    = "dcd98b7102dd2f0e8b11d0f600bfb0c093"
		username = "tom"
		password = "secret"
		uri      = "sip:telcomx.tel.com"
	)

	var (
		ctx          = context.Background()
		registerHits atomic.Int32
	)

	srv, closer, err := newTestSipServer(
		ctx,
		testOnRegister2(&registerHits, username, password, nonce, realm),
	)
	if err != nil {
		t.Fatalf("创建 Server 失败: %v", err)
	}

	defer closer()

	_, sendAndWait, closer, err := newTestSipClient(srv.serverAddr)
	if err != nil {
		t.Fatalf("创建 Client UA 失败: %v", err)
	}

	defer closer()

	cliUA, err := sipgo.NewUA(sipgo.WithUserAgent("test-auth-client"))
	if err != nil {
	}
	defer cliUA.Close()

	fmt.Print("[Client] 发送首次无认证 REGISTER\n")
	res1, err := sendAndWait(newRegisterRequestWithAuth(srv.serverPort, 1, ""))
	if err != nil || res1.StatusCode != 401 {
		t.Fatalf("期望 401，实际 %v %v", err, res1)
	}

	wwwAuth := res1.GetHeader("WWW-Authenticate")
	if wwwAuth == nil {
		t.Fatalf("缺少 WWW-Authenticate")
	}
	chal, err := digest.ParseChallenge(wwwAuth.Value())
	if err != nil {
		t.Fatalf("解析 WWW-Authenticate 失败: %v", err)
	}

	cred, err := digest.Digest(chal, digest.Options{
		Method:   "REGISTER",
		URI:      uri,
		Username: username,
		Password: password,
		Count:    1,
	})
	if err != nil {
		t.Fatalf("计算 Digest 失败: %v", err)
	}

	authVal := cred.String()
	fmt.Printf("[Client] 重发 REGISTER, Authorization: %s\n", authVal)

	res2, err := sendAndWait(newRegisterRequestWithAuth(srv.serverPort, 2, authVal))
	if err != nil || res2.StatusCode != 200 {
		t.Fatalf("期望 200 OK，实际 %v %v", err, res2)
	}
	if registerHits.Load() != 2 {
		t.Fatalf("期望收到 2 次 REGISTER，实际 %d", registerHits.Load())
	}

	srv.cancelAndWait(t)
}
