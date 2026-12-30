package call

import (
	"context"
	"fmt"
	"log"
	"net"
	"sync"

	"github.com/google/uuid"
)

// Direction of a call.
type Direction string

const (
	Inbound  Direction = "inbound"
	Outbound Direction = "outbound"
)

// Status of a call.
type Status string

const (
	StatusRinging    Status = "ringing"
	StatusActive     Status = "active"
	StatusHangingUp  Status = "hanging_up"
	StatusTerminated Status = "terminated"
)

// farEnd returns the human's number: the caller inbound, the callee outbound.
// The near side is our own trunk number, which is the same for everyone.
func farEnd(direction Direction, from, to string) string {
	if direction == Outbound {
		return to
	}
	return from
}

// Call represents a single bridged call between SIP and StreamCoreAI.
type Call struct {
	ID        string    `json:"id"`
	Direction Direction `json:"direction"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Provider  string    `json:"provider"`
	Status    Status    `json:"status"`

	// SIP side RTP
	rtpConn    *net.UDPConn
	rtpPort    int
	remoteAddr *net.UDPAddr

	// Bridge
	bridge *Bridge

	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
}

// CallInfo is the JSON-serializable view of a call.
type CallInfo struct {
	ID        string    `json:"id"`
	Direction Direction `json:"direction"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Provider  string    `json:"provider"`
	Status    Status    `json:"status"`
	RTPPort   int       `json:"rtp_port"`
}

// Ctx returns the call's context.
func (c *Call) Ctx() context.Context {
	return c.ctx
}

// RTPPort returns the local RTP port allocated for this call.
func (c *Call) RTPPort() int {
	return c.rtpPort
}

func (c *Call) Info() CallInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return CallInfo{
		ID:        c.ID,
		Direction: c.Direction,
		From:      c.From,
		To:        c.To,
		Provider:  c.Provider,
		Status:    c.Status,
		RTPPort:   c.rtpPort,
	}
}

// Manager manages active calls and allocates RTP ports.
type Manager struct {
	rtpPortMax, rtpPortMin int
	mu                     sync.RWMutex
	calls                  map[string]*Call

	// RTP port allocation
	portMu   sync.Mutex
	nextPort int

	mediaBackendFactory func() (MediaBackend, error)
}

func NewManager(minPort, maxPort int) *Manager {
	return &Manager{
		calls:      make(map[string]*Call),
		rtpPortMin: minPort,
		rtpPortMax: maxPort,
		nextPort:   minPort,
	}
}

// allocateRTPPort returns the next available even RTP port and opens a UDP listener.
func (m *Manager) allocateRTPPort() (*net.UDPConn, int, error) {
	m.portMu.Lock()
	defer m.portMu.Unlock()

	for port := m.nextPort; port < m.rtpPortMax; port += 2 {
		addr := &net.UDPAddr{Port: port}
		conn, err := net.ListenUDP("udp4", addr)
		if err != nil {
			continue // port in use, try next
		}
		m.nextPort = port + 2
		if m.nextPort >= m.rtpPortMax {
			m.nextPort = m.rtpPortMin
		}
		return conn, port, nil
	}
	// Wrap around and try from beginning
	for port := m.rtpPortMin; port < m.nextPort; port += 2 {
		addr := &net.UDPAddr{Port: port}
		conn, err := net.ListenUDP("udp4", addr)
		if err != nil {
			continue
		}
		m.nextPort = port + 2
		return conn, port, nil
	}
	return nil, 0, fmt.Errorf("no available RTP ports in range %d-%d", m.rtpPortMin, m.rtpPortMax)
}

// SetMediaBackendFactory sets an optional factory for creating a MediaBackend per call.
// If not set, Bridge defaults to ChannelBackend.
func (m *Manager) SetMediaBackendFactory(fn func() (MediaBackend, error)) {
	m.mu.Lock()
	m.mediaBackendFactory = fn
	m.mu.Unlock()
}

// CreateCall sets up a new call: allocates RTP port, connects to StreamCoreAI, returns the Call.
// The caller is responsible for starting the bridge after SIP negotiation completes.
func (m *Manager) CreateCall(ctx context.Context, direction Direction, from, to, provider string) (*Call, error) {
	callID := uuid.New().String()

	rtpConn, rtpPort, err := m.allocateRTPPort()
	if err != nil {
		return nil, fmt.Errorf("allocate RTP port: %w", err)
	}

	callCtx, cancel := context.WithCancel(ctx)

	log.Printf("[call:%s] RTP listener bound on 0.0.0.0:%d", callID, rtpPort)

	call := &Call{
		ID:        callID,
		Direction: direction,
		From:      from,
		To:        to,
		Provider:  provider,
		Status:    StatusRinging,
		rtpConn:   rtpConn,
		rtpPort:   rtpPort,
		ctx:       callCtx,
		cancel:    cancel,
	}

	m.mu.Lock()
	m.calls[callID] = call
	m.mu.Unlock()

	log.Printf("[call:%s] created (%s) from=%s to=%s provider=%s rtp_port=%d",
		callID, direction, from, to, provider, rtpPort)

	return call, nil
}

// StartBridge creates and starts the audio bridge for a call.
// Must be called after the SIP SDP exchange so remoteAddr and codecs are known.
func (m *Manager) StartBridge(
	callID string,
	remoteAddr *net.UDPAddr,
	frontend FrontendCodec,
	backend BackendCodec,
) error {
	m.mu.RLock()
	call, ok := m.calls[callID]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("call %s not found", callID)
	}

	call.mu.Lock()
	call.remoteAddr = remoteAddr
	call.Status = StatusActive
	call.mu.Unlock()

	var mb MediaBackend
	if m.mediaBackendFactory != nil {
		var err error
		mb, err = m.mediaBackendFactory()
		if err != nil {
			return fmt.Errorf("create media backend: %w", err)
		}
	}

	bridge, err := NewBridge(
		call.ctx,
		call.rtpConn,
		remoteAddr,
		frontend,
		backend,
		mb,
	)
	if err != nil {
		return fmt.Errorf("create bridge: %w", err)
	}

	call.mu.Lock()
	call.bridge = bridge
	call.mu.Unlock()

	// Run bridge in background — blocks until context cancelled
	go func() {
		bridge.Start()
		log.Printf("[call:%s] bridge stopped", callID)
	}()

	log.Printf("[call:%s] bridge started, remote=%s", callID, remoteAddr.String())
	return nil
}

// Hangup tears down a call: stops bridge, disconnects streamcoreai, closes RTP.
func (m *Manager) Hangup(callID string) {
	m.mu.Lock()
	call, ok := m.calls[callID]
	if !ok {
		m.mu.Unlock()
		return
	}
	delete(m.calls, callID)
	m.mu.Unlock()

	call.mu.Lock()
	call.Status = StatusTerminated
	call.mu.Unlock()

	call.cancel()

	if call.bridge != nil {
		call.bridge.Stop()
	}
	if call.rtpConn != nil {
		call.rtpConn.Close()
	}

	log.Printf("[call:%s] hung up", callID)
}

// UpdateRemoteAddr updates the SIP peer's RTP address for an active call (e.g. after re-INVITE).
func (m *Manager) UpdateRemoteAddr(callID string, addr *net.UDPAddr) {
	m.mu.RLock()
	call, ok := m.calls[callID]
	m.mu.RUnlock()
	if !ok {
		return
	}
	call.mu.Lock()
	call.remoteAddr = addr
	call.mu.Unlock()
	if call.bridge != nil {
		call.bridge.SetRemoteAddr(addr)
	}
}

// Get returns a call by ID.
func (m *Manager) Get(callID string) (*Call, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.calls[callID]
	return c, ok
}

// List returns info about all active calls.
func (m *Manager) List() []CallInfo {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]CallInfo, 0, len(m.calls))
	for _, c := range m.calls {
		out = append(out, c.Info())
	}
	return out
}

// HangupAll tears down all active calls.
func (m *Manager) HangupAll() {
	m.mu.RLock()
	ids := make([]string, 0, len(m.calls))
	for id := range m.calls {
		ids = append(ids, id)
	}
	m.mu.RUnlock()

	for _, id := range ids {
		m.Hangup(id)
	}
}
