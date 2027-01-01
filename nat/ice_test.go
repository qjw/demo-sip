package nat_test

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/pion/ice/v4"
)

func newTestAgent(t *testing.T, isControlling bool) (*ice.Agent, string, string) {
	t.Helper()

	opts := []ice.AgentOption{
		ice.WithNetworkTypes([]ice.NetworkType{ice.NetworkTypeUDP4}),
	}

	agent, err := ice.NewAgentWithOptions(opts...)
	if err != nil {
		t.Fatalf("NewAgentWithOptions failed (controlling=%v): %v", isControlling, err)
	}

	ufrag, pwd, err := agent.GetLocalUserCredentials()
	if err != nil {
		_ = agent.Close()
		t.Fatalf("GetLocalUserCredentials failed: %v", err)
	}

	t.Cleanup(func() {
		_ = agent.Close()
	})

	return agent, ufrag, pwd
}

func TestICEAgent_ConnectivityAndDataTransfer(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	agentA, ufragA, pwdA := newTestAgent(t, true)
	agentB, ufragB, pwdB := newTestAgent(t, false)

	var (
		muA, muB          sync.Mutex
		gatheredA         []ice.Candidate
		gatheredB         []ice.Candidate
		doneA             = make(chan struct{})
		doneB             = make(chan struct{})
		onceA, onceB      sync.Once
		connectedA        = make(chan struct{})
		connectedB        = make(chan struct{})
		onceConnA, onceCA sync.Once
	)

	if err := agentA.OnCandidate(func(c ice.Candidate) {
		muA.Lock()
		defer muA.Unlock()
		if c != nil {
			gatheredA = append(gatheredA, c)
			_ = agentB.AddRemoteCandidate(c)
			return
		}
		onceA.Do(func() { close(doneA) })
	}); err != nil {
		t.Fatalf("agentA.OnCandidate failed: %v", err)
	}

	if err := agentB.OnCandidate(func(c ice.Candidate) {
		muB.Lock()
		defer muB.Unlock()
		if c != nil {
			gatheredB = append(gatheredB, c)
			_ = agentA.AddRemoteCandidate(c)
			return
		}
		onceB.Do(func() { close(doneB) })
	}); err != nil {
		t.Fatalf("agentB.OnCandidate failed: %v", err)
	}

	var statesA, statesB []ice.ConnectionState
	if err := agentA.OnConnectionStateChange(func(s ice.ConnectionState) {
		muA.Lock()
		statesA = append(statesA, s)
		muA.Unlock()
		if s == ice.ConnectionStateConnected || s == ice.ConnectionStateCompleted {
			onceConnA.Do(func() { close(connectedA) })
		}
	}); err != nil {
		t.Fatalf("agentA.OnConnectionStateChange failed: %v", err)
	}

	if err := agentB.OnConnectionStateChange(func(s ice.ConnectionState) {
		muB.Lock()
		statesB = append(statesB, s)
		muB.Unlock()
		if s == ice.ConnectionStateConnected || s == ice.ConnectionStateCompleted {
			onceCA.Do(func() { close(connectedB) })
		}
	}); err != nil {
		t.Fatalf("agentB.OnConnectionStateChange failed: %v", err)
	}

	// 交换远端凭据
	if err := agentA.SetRemoteCredentials(ufragB, pwdB); err != nil {
		t.Fatalf("agentA.SetRemoteCredentials failed: %v", err)
	}
	if err := agentB.SetRemoteCredentials(ufragA, pwdA); err != nil {
		t.Fatalf("agentB.SetRemoteCredentials failed: %v", err)
	}

	// 启动连通性检查协程
	type connResult struct {
		conn ice.Conn // 若版本返回 net.Conn 可直接改为 net.Conn
		err  error
	}
	_ = connResult{}

	connACh := make(chan any, 1)
	connBCh := make(chan any, 1)

	go func() {
		conn, err := agentA.Dial(ctx, ufragB, pwdB)
		if err != nil {
			connACh <- err
			return
		}
		connACh <- conn
	}()

	go func() {
		conn, err := agentB.Accept(ctx, ufragA, pwdA)
		if err != nil {
			connBCh <- err
			return
		}
		connBCh <- conn
	}()

	// 收集候选地址
	if err := agentA.GatherCandidates(); err != nil {
		t.Fatalf("agentA.GatherCandidates failed: %v", err)
	}
	if err := agentB.GatherCandidates(); err != nil {
		t.Fatalf("agentB.GatherCandidates failed: %v", err)
	}

	// 等待收集完成（本机测试环境通常极快）
	select {
	case <-doneA:
	case <-ctx.Done():
		t.Fatal("timeout waiting for agentA candidate gathering")
	}
	select {
	case <-doneB:
	case <-ctx.Done():
		t.Fatal("timeout waiting for agentB candidate gathering")
	}

	muA.Lock()
	countA := len(gatheredA)
	muA.Unlock()
	muB.Lock()
	countB := len(gatheredB)
	muB.Unlock()

	if countA == 0 || countB == 0 {
		t.Fatalf("expected gathered candidates > 0, got A=%d, B=%d", countA, countB)
	}

	// 等待双方进入 Connected/Completed
	select {
	case <-connectedA:
	case <-ctx.Done():
		t.Fatal("timeout waiting for agentA connected")
	}
	select {
	case <-connectedB:
	case <-ctx.Done():
		t.Fatal("timeout waiting for agentB connected")
	}

	// 获取连接并验证双向通信
	var connA, connB io.ReadWriteCloser
	select {
	case v := <-connACh:
		if err, ok := v.(error); ok {
			t.Fatalf("agentA.Dial failed: %v", err)
		}
		connA = v.(io.ReadWriteCloser)
	case <-ctx.Done():
		t.Fatal("timeout waiting for Dial result")
	}
	defer func() { _ = connA.Close() }()

	select {
	case v := <-connBCh:
		if err, ok := v.(error); ok {
			t.Fatalf("agentB.Accept failed: %v", err)
		}
		connB = v.(io.ReadWriteCloser)
	case <-ctx.Done():
		t.Fatal("timeout waiting for Accept result")
	}
	defer func() { _ = connB.Close() }()

	const payload = "ping-from-pion-ice-v4"
	if _, err := connA.Write([]byte(payload)); err != nil {
		t.Fatalf("connA.Write failed: %v", err)
	}

	buf := make([]byte, len(payload)+16)
	_ = connA // 保持引用
	if rwc, ok := connB.(interface{ SetReadDeadline(time.Time) error }); ok {
		_ = rwc.SetReadDeadline(time.Now().Add(3 * time.Second))
	}
	n, err := connB.Read(buf)
	if err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("connB.Read failed: %v", err)
	}
	if string(buf[:n]) != payload {
		t.Fatalf("unexpected payload: got %q, want %q", string(buf[:n]), payload)
	}

	// 验证选出的 CandidatePair 统计信息
	pair, err := agentA.GetSelectedCandidatePair()
	if err != nil {
		t.Fatalf("GetSelectedCandidatePair failed: %v", err)
	}
	if pair == nil {
		t.Fatal("expected non-nil selected candidate pair")
	}
}

func TestICEAgent_RestartCredentials(t *testing.T) {
	agent, oldUfrag, oldPwd := newTestAgent(t, true)

	const nextUfrag = "restartedUfrag01"
	const nextPwd = "restartedPasswordSecret01"

	if err := agent.Restart(nextUfrag, nextPwd); err != nil {
		t.Fatalf("Restart failed: %v", err)
	}

	newUfrag, newPwd, err := agent.GetLocalUserCredentials()
	if err != nil {
		t.Fatalf("GetLocalUserCredentials after Restart failed: %v", err)
	}

	if newUfrag != nextUfrag || newPwd != nextPwd {
		t.Fatalf("unexpected credentials after Restart: got (%q, %q), want (%q, %q)",
			newUfrag, newPwd, nextUfrag, nextPwd)
	}
	if newUfrag == oldUfrag && newPwd == oldPwd {
		t.Fatal("expected credentials to rotate after Restart")
	}
}
