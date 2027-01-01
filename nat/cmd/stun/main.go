package main

import (
	"context"
	"encoding/binary"
	"errors"
	"log"
	"net"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

const (
	stunMagicCookie uint32 = 0x2112A442
	msgBindingReq   uint16 = 0x0001
	msgBindingResp  uint16 = 0x0101
	attrXorMapped   uint16 = 0x0020
)

func main() {
	addr := ":3478"
	conn, err := net.ListenPacket("udp4", addr)
	if err != nil {
		log.Fatalf("listen failed: %v", err)
	}
	log.Printf("STUN server listening on %s", addr)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		serve(conn)
	}()

	<-ctx.Done()
	log.Printf("shutting down STUN server...")
	_ = conn.Close() // 打断阻塞的 ReadFrom

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		log.Printf("STUN server stopped cleanly")
	case <-time.After(3 * time.Second):
		log.Printf("shutdown timed out")
	}
}

func serve(conn net.PacketConn) {
	buf := make([]byte, 1500)
	for {
		n, raddr, err := conn.ReadFrom(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			continue
		}
		if n < 20 {
			continue
		}

		msgType := binary.BigEndian.Uint16(buf[0:2])
		cookie := binary.BigEndian.Uint32(buf[4:8])
		if msgType != msgBindingReq || cookie != stunMagicCookie {
			continue
		}

		udpAddr, ok := raddr.(*net.UDPAddr)
		if !ok {
			continue
		}
		ip4 := udpAddr.IP.To4()
		if ip4 == nil {
			continue
		}

		// 构造 XOR-MAPPED-ADDRESS 属性 (IPv4: 4字节头 + 4字节地址 = 8字节)
		attr := make([]byte, 12)
		binary.BigEndian.PutUint16(attr[0:2], attrXorMapped)
		binary.BigEndian.PutUint16(attr[2:4], 8)
		attr[4] = 0x00 // reserved
		attr[5] = 0x01 // IPv4

		xPort := uint16(udpAddr.Port) ^ uint16(stunMagicCookie>>16)
		binary.BigEndian.PutUint16(attr[6:8], xPort)

		cookieBytes := make([]byte, 4)
		binary.BigEndian.PutUint32(cookieBytes, stunMagicCookie)
		for i := 0; i < 4; i++ {
			attr[8+i] = ip4[i] ^ cookieBytes[i]
		}

		// 构造 STUN Binding Success Response (20字节头 + 12字节属性)
		resp := make([]byte, 20+len(attr))
		binary.BigEndian.PutUint16(resp[0:2], msgBindingResp)
		binary.BigEndian.PutUint16(resp[2:4], uint16(len(attr)))
		binary.BigEndian.PutUint32(resp[4:8], stunMagicCookie)
		copy(resp[8:20], buf[8:20]) // 回显 Transaction ID
		copy(resp[20:], attr)

		_, _ = conn.WriteTo(resp, raddr)
	}
}
