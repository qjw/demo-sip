package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/stun/v4"
)

type signalMsg struct {
	SessionID  string   `json:"session_id"`
	Ufrag      string   `json:"ufrag"`
	Pwd        string   `json:"pwd"`
	Candidates []string `json:"candidates"`
}

func tryConnect(
	ctx context.Context,
	role string,
	stunURI *stun.URI,
	signalOut string,
	signalIn string,
	attempt int,
	prevRemoteID string,
	lanIP net.IP,
) (conn *ice.Conn, remoteID string, cleanup func(), err error) {
	opts := []ice.AgentOption{
		ice.WithNetworkTypes([]ice.NetworkType{ice.NetworkTypeUDP4}),
		ice.WithUrls([]*stun.URI{stunURI}),
	}
	if lanIP != nil {
		// 只收集内网网卡的 host 候选地址，避免共享网络命名空间里的 WAN 地址泄漏
		opts = append(opts, ice.WithIPFilter(func(ip net.IP) bool {
			return ip.Equal(lanIP)
		}))
	}
	agent, err := ice.NewAgentWithOptions(opts...)
	if err != nil {
		return nil, "", func() {}, fmt.Errorf("NewAgentWithOptions: %w", err)
	}

	var once sync.Once
	cleanup = func() {
		once.Do(func() {
			_ = agent.Close()
		})
	}

	var (
		mu         sync.Mutex
		candidates []string
	)
	if err := agent.OnCandidate(func(c ice.Candidate) {
		if c == nil {
			return
		}
		mu.Lock()
		candidates = append(candidates, c.Marshal())
		mu.Unlock()
	}); err != nil {
		cleanup()
		return nil, "", func() {}, fmt.Errorf("OnCandidate: %w", err)
	}

	if err := agent.GatherCandidates(); err != nil {
		cleanup()
		return nil, "", func() {}, fmt.Errorf("GatherCandidates: %w", err)
	}

	// 实验环境等待 host/srflx 收集；若 ctx 提前取消则尽早退出
	select {
	case <-ctx.Done():
		cleanup()
		return nil, "", func() {}, ctx.Err()
	case <-time.After(1500 * time.Millisecond):
	}

	ufrag, pwd, err := agent.GetLocalUserCredentials()
	if err != nil {
		cleanup()
		return nil, "", func() {}, fmt.Errorf("GetLocalUserCredentials: %w", err)
	}

	mu.Lock()
	localMsg := signalMsg{
		SessionID:  fmt.Sprintf("%s-%d-%d", role, os.Getpid(), attempt),
		Ufrag:      ufrag,
		Pwd:        pwd,
		Candidates: append([]string(nil), candidates...),
	}
	mu.Unlock()

	raw, err := json.Marshal(localMsg)
	if err != nil {
		cleanup()
		return nil, "", func() {}, fmt.Errorf("marshal signal: %w", err)
	}
	if err := writeLocalSignal(signalOut, raw); err != nil {
		cleanup()
		return nil, "", func() {}, fmt.Errorf("write local signal: %w", err)
	}

	remoteMsg, err := readRemoteSignalFresh(ctx, signalIn, prevRemoteID)
	if err != nil {
		cleanup()
		return nil, "", func() {}, fmt.Errorf("read remote signal: %w", err)
	}
	remoteID = remoteMsg.SessionID

	if err := agent.SetRemoteCredentials(remoteMsg.Ufrag, remoteMsg.Pwd); err != nil {
		cleanup()
		return nil, remoteID, func() {}, fmt.Errorf("SetRemoteCredentials: %w", err)
	}
	for idx, line := range remoteMsg.Candidates {
		log.Printf("attempt %d remote candidate %d: %s", attempt, idx, line)
		c, err := ice.UnmarshalCandidate(line)
		if err != nil {
			log.Printf("skip candidate %q: %v", line, err)
			continue
		}

		log.Printf("AddRemoteCandidate %s", c.String())
		if err := agent.AddRemoteCandidate(c); err != nil {
			log.Printf("AddRemoteCandidate: %v", err)
		}
	}

	if role == "client" {
		log.Printf("attempt %d dialing...", attempt)
		conn, err = agent.Dial(ctx, remoteMsg.Ufrag, remoteMsg.Pwd)
	} else {
		log.Printf("attempt %d accepting...", attempt)
		conn, err = agent.Accept(ctx, remoteMsg.Ufrag, remoteMsg.Pwd)
	}
	if err != nil {
		cleanup()
		return nil, remoteID, func() {}, fmt.Errorf("%s connect: %w", role, err)
	}

	log.Print("GetSelectedCandidatePair")
	if pair, err := agent.GetSelectedCandidatePair(); err == nil && pair != nil {
		log.Printf("ICE connected! selected pair: %s <-> %s", pair.Local.String(), pair.Remote.String())
	} else {
		log.Printf("ICE connected! (pair err: %v)", err)
	}

	origCleanup := cleanup
	cleanup = func() {
		_ = conn.Close()
		origCleanup()
	}
	return conn, remoteID, cleanup, nil
}

func readRemoteSignalFresh(ctx context.Context, path string, prevID string) (signalMsg, error) {
	if path == "-" {
		return readRemoteSignal(ctx, path)
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return signalMsg{}, ctx.Err()
		case <-ticker.C:
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			msg, err := parseSignalLine(string(data))
			if err != nil || msg.Ufrag == "" {
				continue
			}
			// 兼容旧信令格式（SessionID 为空时放行）；有 SessionID 时跳过上一轮已用过的信令
			if msg.SessionID != "" && msg.SessionID == prevID {
				continue
			}
			return msg, nil
		}
	}
}

func main() {
	role := flag.String("role", "client", "client or server")
	stunAddr := flag.String("stun", "stun:172.30.0.100:3478", "STUN URL")
	signalOut := flag.String("signal-out", "", "write local signal JSON to file (empty = stdout)")
	signalIn := flag.String("signal-in", "-", "read remote signal JSON from file (- = stdin)")
	interval := flag.Duration("interval", time.Second, "client send interval")
	lanIP := flag.String("lan-ip", "", "only gather host candidates on this private IP")
	flag.Parse()

	var localIP net.IP
	if *lanIP != "" {
		localIP = net.ParseIP(*lanIP)
		if localIP == nil {
			log.Fatalf("invalid lan-ip: %s", *lanIP)
		}
	}

	log.Print("app start run ", *role)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	log.Print("run stunAddr", *stunAddr)
	u, err := stun.ParseURI(*stunAddr)
	if err != nil {
		log.Fatalf("parse stun uri: %v", err)
	}

	var lastRemoteID string

	for attempt := 1; ctx.Err() == nil; attempt++ {
		attemptCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		conn, remoteID, cleanup, err := tryConnect(
			attemptCtx,
			*role,
			u,
			*signalOut,
			*signalIn,
			attempt,
			lastRemoteID,
			localIP,
		)
		cancel()
		if remoteID != "" {
			lastRemoteID = remoteID
		}

		if err != nil {
			log.Printf("attempt %d failed: %v, retrying...", attempt, err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
				continue
			}
		}

		if *role == "client" {
			runClient(ctx, conn, *interval)
		} else {
			runServer(ctx, conn)
		}
		cleanup()
		return
	}
}

func writeLocalSignal(path string, raw []byte) error {
	if path == "" {
		fmt.Printf("LOCAL_SIGNAL: %s\n", string(raw))
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func readRemoteSignal(ctx context.Context, path string) (signalMsg, error) {
	if path == "-" {
		fmt.Fprintln(os.Stderr, "Paste REMOTE_SIGNAL JSON and press Enter:")
		reader := bufio.NewReader(os.Stdin)
		line, err := reader.ReadString('\n')
		if err != nil {
			return signalMsg{}, err
		}
		return parseSignalLine(line)
	}

	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return signalMsg{}, ctx.Err()
		case <-ticker.C:
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			msg, err := parseSignalLine(string(data))
			if err == nil && msg.Ufrag != "" {
				return msg, nil
			}
		}
	}
}

func parseSignalLine(line string) (signalMsg, error) {
	line = strings.TrimSpace(line)
	line = strings.TrimPrefix(line, "REMOTE_SIGNAL:")
	line = strings.TrimPrefix(line, "LOCAL_SIGNAL:")
	line = strings.TrimSpace(line)

	var msg signalMsg
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return signalMsg{}, err
	}
	return msg, nil
}

func runClient(ctx context.Context, conn *ice.Conn, interval time.Duration) {
	log.Print("start client")
	go func() {
		log.Print("run client recver")
		buf := make([]byte, 2048)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				log.Print("run client recver err", err)
				return
			}
			log.Printf("client recv: %s", string(buf[:n]))
		}
	}()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var idx int
	for {
		select {
		case <-ctx.Done():
			log.Print("run client ctx", ctx.Err())
			return
		case <-ticker.C:
			msg := fmt.Sprintf("%d", idx)
			log.Print("run client send", msg)
			if _, err := conn.Write([]byte(msg)); err != nil {
				log.Printf("client write err: %v", err)
				return
			}
			log.Printf("client sent idx=%d", idx)
			idx++
		}
	}
}

func runServer(ctx context.Context, conn *ice.Conn) {
	log.Print("start server")
	buf := make([]byte, 2048)
	go func() {
		<-ctx.Done()
		log.Print("run server ctx", ctx.Err())
		_ = conn.Close()
	}()

	for {
		log.Print("run server read")
		n, err := conn.Read(buf)
		if err != nil {
			log.Print("run server read err", err)
			return
		}
		idx := strings.TrimSpace(string(buf[:n]))
		reply := fmt.Sprintf("recv %s", idx)
		log.Printf("server recv idx=%s, reply=%q", idx, reply)
		if _, err := conn.Write([]byte(reply)); err != nil {
			log.Printf("server write err: %v", err)
			return
		}
	}
}
