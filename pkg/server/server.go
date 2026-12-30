package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"
	"github.com/qjw/demo-sip/pkg/call"
	"github.com/qjw/demo-sip/pkg/config"
)

// Server is the SIP server that handles incoming and outgoing calls.
type Server struct {
	cfg        *config.Config
	callMgr    *call.Manager
	ua         *sipgo.UserAgent
	server     *sipgo.Server
	client     *sipgo.Client
	dc         *sipgo.DialogClientCache
	externalIP string

	// Track SIP dialogs for BYE handling and dynamic REGISTER nonces
	mu         sync.Mutex
	sipDialogs map[string]*sipDialog // internal callID -> dialog state
	nonces     map[string]time.Time  // nonce -> expiration time
}

// sipDialog tracks SIP dialog state for sending BYE.
type sipDialog struct {
	callIDHeader string
}

// New creates a new SIP server.
func NewSipServer(cfg *config.Config, callMgr *call.Manager) (*Server, error) {
	if cfg == nil || cfg.SIP == nil || cfg.User == nil {
		panic("empty cfg")
	}

	if cfg.SIP.Agent == "" {
		cfg.SIP.Agent = "CommonSip/1.0"
	}

	if cfg.SIP.FrontendCodec == "" {
		cfg.SIP.FrontendCodec = "PCMU"
	}

	externalIP := cfg.SIP.ExternalIP
	if externalIP == "" {
		ip, err := detectExternalIP()
		if err != nil {
			return nil, fmt.Errorf("detect external IP: %w", err)
		}
		externalIP = ip
	}

	ua, err := sipgo.NewUA(sipgo.WithUserAgent(cfg.SIP.Agent))
	if err != nil {
		return nil, fmt.Errorf("create UA: %w", err)
	}

	srv, err := sipgo.NewServer(ua)
	if err != nil {
		return nil, fmt.Errorf("create server: %w", err)
	}

	cl, err := sipgo.NewClient(ua)
	if err != nil {
		return nil, fmt.Errorf("create client: %w", err)
	}

	contactHDR := sip.ContactHeader{
		Address: sip.Uri{
			Host: externalIP,
			Port: 5060,
		},
	}
	dc := sipgo.NewDialogClientCache(cl, contactHDR)

	s := &Server{
		cfg:        cfg,
		callMgr:    callMgr,
		ua:         ua,
		server:     srv,
		client:     cl,
		dc:         dc,
		externalIP: externalIP,
		sipDialogs: make(map[string]*sipDialog),
		nonces:     make(map[string]time.Time),
	}

	srv.OnRegister(s.handleRegister)
	srv.OnInvite(s.handleInvite)
	srv.OnBye(s.handleBye)
	srv.OnAck(s.handleAck)
	srv.OnCancel(s.handleCancel)

	return s, nil
}

// ListenAndServe starts the SIP server on the configured address.
func (s *Server) ListenAndServe(ctx context.Context) error {
	log.Printf("[sip] listening on %s (external IP: %s)", s.cfg.SIP.ListenAddr, s.externalIP)
	return s.server.ListenAndServe(ctx, "udp", s.cfg.SIP.ListenAddr)
}

// handleRegister processes incoming SIP REGISTER requests with Digest authentication.
func (s *Server) handleRegister(req *sip.Request, tx sip.ServerTransaction) {
	realm, expires := "demo-sip", 600
	var users map[string]string
	if s.cfg.User != nil {
		if s.cfg.User.Realm != "" {
			realm = s.cfg.User.Realm
		}
		if s.cfg.User.Expires > 0 {
			expires = s.cfg.User.Expires
		}
		users = s.cfg.User.Users
	}

	authHdr := req.GetHeader("Authorization")
	if authHdr == nil {
		s.respondUnauthorized(req, tx, realm)
		return
	}

	cred, err := digest.ParseCredentials(authHdr.Value())
	if err != nil {
		log.Printf("[sip] REGISTER parse Authorization failed: %v", err)
		s.respondUnauthorized(req, tx, realm)
		return
	}

	if !s.consumeNonce(cred.Nonce) {
		log.Printf("[sip] REGISTER invalid or expired nonce for user %s", cred.Username)
		s.respondUnauthorized(req, tx, realm)
		return
	}

	password, ok := users[cred.Username]
	if !ok || cred.Realm != realm {
		log.Printf("[sip] REGISTER unknown user %s or realm mismatch", cred.Username)
		_ = tx.Respond(sip.NewResponseFromRequest(req, 401, "Unauthorized", nil))
		return
	}

	var qop []string
	if cred.QOP != "" {
		qop = []string{cred.QOP}
	}
	expectedCred, err := digest.Digest(
		&digest.Challenge{
			Realm:     realm,
			Nonce:     cred.Nonce,
			Algorithm: cred.Algorithm,
			QOP:       qop,
		},
		digest.Options{
			Method:   "REGISTER",
			URI:      cred.URI,
			Username: cred.Username,
			Password: password,
			Count:    cred.Nc,
			Cnonce:   cred.Cnonce,
		},
	)
	if err != nil || cred.Response != expectedCred.Response {
		log.Printf("[sip] REGISTER auth failed for user %s", cred.Username)
		_ = tx.Respond(sip.NewResponseFromRequest(req, 401, "Unauthorized", nil))
		return
	}

	res := sip.NewResponseFromRequest(req, 200, "OK", nil)
	if contact := req.GetHeader("Contact"); contact != nil {
		res.AppendHeader(contact)
	}
	res.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
	if err := tx.Respond(res); err != nil {
		log.Printf("[sip] failed to send 200 OK for REGISTER: %v", err)
		return
	}
	log.Printf("[sip] REGISTER succeeded for user %s", cred.Username)
}

func (s *Server) respondUnauthorized(req *sip.Request, tx sip.ServerTransaction, realm string) {
	nonce := s.issueNonce()
	res := sip.NewResponseFromRequest(req, 401, "Unauthorized", nil)
	chal := &digest.Challenge{
		Realm:     realm,
		Nonce:     nonce,
		Algorithm: "MD5",
	}
	res.AppendHeader(sip.NewHeader("WWW-Authenticate", chal.String()))
	_ = tx.Respond(res)
}

func (s *Server) issueNonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	nonce := hex.EncodeToString(b)

	now := time.Now()
	s.mu.Lock()
	for k, exp := range s.nonces {
		if now.After(exp) {
			delete(s.nonces, k)
		}
	}
	s.nonces[nonce] = now.Add(5 * time.Minute)
	s.mu.Unlock()
	return nonce
}

func (s *Server) consumeNonce(nonce string) bool {
	if nonce == "" {
		return false
	}
	now := time.Now()
	s.mu.Lock()
	exp, ok := s.nonces[nonce]
	if ok {
		delete(s.nonces, nonce)
	}
	s.mu.Unlock()
	return ok && now.Before(exp)
}

// handleInvite processes incoming SIP INVITE requests.
// It also handles re-INVITEs (same Call-ID) by updating the existing call's
// remote RTP address instead of creating a new call.
func (s *Server) handleInvite(req *sip.Request, tx sip.ServerTransaction) {
	fromUser, toUser := "", ""
	if from := req.From(); from != nil {
		fromUser = from.Address.User
	}

	if to := req.To(); to != nil {
		toUser = to.Address.User
	}

	// Check for re-INVITE (same SIP Call-ID as an existing call)
	callIDHdr := req.CallID()
	callIDVal := ""
	if callIDHdr != nil {
		callIDVal = callIDHdr.Value()
	}

	if existingCallID := s.findCallByDialogID(callIDVal); existingCallID != "" {
		s.handleReInvite(req, tx, existingCallID)
		return
	}

	log.Printf("[sip] INVITE from %s to %s", fromUser, toUser)

	// Send 100 Trying
	res100 := sip.NewResponseFromRequest(req, 100, "Trying", nil)
	if err := tx.Respond(res100); err != nil {
		log.Printf("[sip] failed to send 100: %v", err)
		return
	}

	// Send 180 Ringing so the caller hears ringback tone
	res180 := sip.NewResponseFromRequest(req, 180, "Ringing", nil)
	if err := tx.Respond(res180); err != nil {
		log.Printf("[sip] failed to send 180: %v", err)
	}

	// Parse the incoming SDP to extract remote RTP address and negotiate codec
	remoteIP, remotePort, codec, err := parseSDPConnection(string(req.Body()), s.cfg.SIP.FrontendCodec)
	if err != nil {
		log.Printf("[sip] failed to negotiate SDP: %v", err)
		res488 := sip.NewResponseFromRequest(req, 488, "Not Acceptable Here", nil)
		tx.Respond(res488)
		return
	}
	remoteAddr := &net.UDPAddr{IP: net.ParseIP(remoteIP), Port: remotePort}

	// Create the call (connects to StreamCoreAI)
	c, err := s.callMgr.CreateCall(context.Background(), call.Inbound, fromUser, toUser, "inbound")
	if err != nil {
		log.Printf("[sip] failed to create call: %v", err)
		res500 := sip.NewResponseFromRequest(req, 500, "Internal Server Error", nil)
		tx.Respond(res500)
		return
	}

	// Build our SDP answer
	sdpAnswer := s.buildSDP(c, codec)

	// Send 200 OK with SDP
	res200 := sip.NewResponseFromRequest(req, 200, "OK", []byte(sdpAnswer))
	res200.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	res200.AppendHeader(sip.NewHeader(
		"Contact",
		fmt.Sprintf("<sip:%s@%s:5060;transport=udp>", toUser, s.externalIP)),
	)

	if err := tx.Respond(res200); err != nil {
		log.Printf("[sip] failed to send 200 OK: %v", err)
		s.callMgr.Hangup(c.ID)
		return
	}

	// Store dialog info for later BYE handling
	s.mu.Lock()
	s.sipDialogs[c.ID] = &sipDialog{callIDHeader: callIDVal}
	s.mu.Unlock()

	backendCodec, err := call.NewBackendCodec(s.cfg.SIP.BackendCodec)
	if err != nil {
		log.Printf("[sip] invalid backend codec: %v", err)
		s.callMgr.Hangup(c.ID)
		return
	}

	// Start the audio bridge
	if err := s.callMgr.StartBridge(c.ID, remoteAddr, codec, backendCodec); err != nil {
		log.Printf("[sip] failed to start bridge: %v", err)
		s.callMgr.Hangup(c.ID)
		return
	}
}

// findCallByDialogID returns the internal call ID for a SIP Call-ID, or "" if not found.
func (s *Server) findCallByDialogID(sipCallID string) string {
	if sipCallID == "" {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for cID, dialog := range s.sipDialogs {
		if dialog.callIDHeader == sipCallID {
			return cID
		}
	}
	return ""
}

// handleReInvite processes a re-INVITE for an existing call dialog.
// It updates the remote RTP address and responds with the existing call's SDP.
func (s *Server) handleReInvite(req *sip.Request, tx sip.ServerTransaction, callID string) {
	log.Printf("[sip] re-INVITE for existing call %s", callID)

	// Send 100 Trying
	res100 := sip.NewResponseFromRequest(req, 100, "Trying", nil)
	if err := tx.Respond(res100); err != nil {
		log.Printf("[sip] failed to send 100 for re-INVITE: %v", err)
		return
	}

	// Parse the new SDP
	remoteIP, remotePort, codec, err := parseSDPConnection(string(req.Body()), s.cfg.SIP.FrontendCodec)
	if err != nil {
		log.Printf("[sip] failed to negotiate re-INVITE SDP: %v", err)
		res488 := sip.NewResponseFromRequest(req, 488, "Not Acceptable Here", nil)
		tx.Respond(res488)
		return
	}
	newAddr := &net.UDPAddr{IP: net.ParseIP(remoteIP), Port: remotePort}
	log.Printf("[sip] re-INVITE updating remote to %s", newAddr)

	// Update the bridge's remote address
	s.callMgr.UpdateRemoteAddr(callID, newAddr)

	// Get existing call to build SDP with same RTP port
	c, ok := s.callMgr.Get(callID)
	if !ok {
		res500 := sip.NewResponseFromRequest(req, 500, "Call not found", nil)
		tx.Respond(res500)
		return
	}

	sdpAnswer := s.buildSDP(c, codec)
	res200 := sip.NewResponseFromRequest(req, 200, "OK", []byte(sdpAnswer))
	res200.AppendHeader(sip.NewHeader("Content-Type", "application/sdp"))
	if err := tx.Respond(res200); err != nil {
		log.Printf("[sip] failed to send 200 OK for re-INVITE: %v", err)
	}
}

// handleBye processes SIP BYE requests.
func (s *Server) handleBye(req *sip.Request, tx sip.ServerTransaction) {
	callIDVal := ""
	if h := req.CallID(); h != nil {
		callIDVal = h.Value()
	}
	log.Printf("[sip] BYE for Call-ID: %s", callIDVal)

	// Find the call by SIP Call-ID
	s.mu.Lock()
	var foundCallID string
	for cID, dialog := range s.sipDialogs {
		if dialog.callIDHeader == callIDVal {
			foundCallID = cID
			delete(s.sipDialogs, cID)
			break
		}
	}
	s.mu.Unlock()

	if foundCallID != "" {
		s.callMgr.Hangup(foundCallID)
	}

	res200 := sip.NewResponseFromRequest(req, 200, "OK", nil)
	tx.Respond(res200)
}

// handleAck processes SIP ACK requests (completes INVITE 3-way handshake).
func (s *Server) handleAck(req *sip.Request, tx sip.ServerTransaction) {
	callIDVal := ""
	if h := req.CallID(); h != nil {
		callIDVal = h.Value()
	}
	log.Printf("[sip] ACK received for Call-ID: %s", callIDVal)
}

// handleCancel processes SIP CANCEL requests.
func (s *Server) handleCancel(req *sip.Request, tx sip.ServerTransaction) {
	callIDVal := ""
	if h := req.CallID(); h != nil {
		callIDVal = h.Value()
	}
	log.Printf("[sip] CANCEL for Call-ID: %s", callIDVal)

	s.mu.Lock()
	var foundCallID string
	for cID, dialog := range s.sipDialogs {
		if dialog.callIDHeader == callIDVal {
			foundCallID = cID
			delete(s.sipDialogs, cID)
			break
		}
	}
	s.mu.Unlock()

	if foundCallID != "" {
		s.callMgr.Hangup(foundCallID)
	}

	res200 := sip.NewResponseFromRequest(req, 200, "OK", nil)
	tx.Respond(res200)
}

// MakeCall initiates an outgoing SIP call via the specified provider.
// func (s *Server) MakeCall(ctx context.Context, to, providerName string) (*call.Call, error) {
// 	prov, err := s.providers.Get(providerName)
// 	if err != nil {
// 		return nil, err
// 	}

// 	callerID := prov.CallerID()

// 	// Create the call (connects to StreamCoreAI)
// 	c, err := s.callMgr.CreateCall(ctx, call.Outbound, callerID, to, providerName)
// 	if err != nil {
// 		return nil, fmt.Errorf("create call: %w", err)
// 	}

// 	// Build SDP offer
// 	sdpOffer := s.buildSDP(c)

// 	// Construct SIP INVITE using Dialog Client
// 	host := prov.OutboundHost()
// 	uriHost, uriPort := host, 5060
// 	if h, p, err := net.SplitHostPort(host); err == nil {
// 		uriHost = h
// 		fmt.Sscanf(p, "%d", &uriPort)
// 	}
// 	recipientURI := sip.Uri{
// 		User: to,
// 		Host: uriHost,
// 		Port: uriPort,
// 	}

// 	log.Printf("[sip] sending INVITE to sip:%s@%s via %s", to, host, providerName)

// 	sess, err := s.dc.Invite(ctx, recipientURI, []byte(sdpOffer),
// 		sip.NewHeader("Content-Type", "application/sdp"),
// 	)
// 	if err != nil {
// 		s.callMgr.Hangup(c.ID)
// 		return nil, fmt.Errorf("send INVITE: %w", err)
// 	}

// 	// Handle dialog in background
// 	go s.handleOutboundDialog(c, sess)

// 	return c, nil
// }

// handleOutboundDialog processes the SIP dialog for an outgoing call.
func (s *Server) handleOutboundDialog(c *call.Call, sess *sipgo.DialogClientSession) {
	defer sess.Close()

	// Wait for answer (blocks until 200 OK or failure)
	err := sess.WaitAnswer(c.Ctx(), sipgo.AnswerOptions{})
	if err != nil {
		log.Printf("[sip] outbound call %s failed: %v", c.ID, err)
		s.callMgr.Hangup(c.ID)
		return
	}

	log.Printf("[sip] outbound call %s answered", c.ID)

	// Send ACK
	if err := sess.Ack(c.Ctx()); err != nil {
		log.Printf("[sip] failed to send ACK for call %s: %v", c.ID, err)
		s.callMgr.Hangup(c.ID)
		return
	}

	// Parse SDP from 200 OK
	res := sess.InviteResponse
	remoteIP, remotePort, codec, err := parseSDPConnection(string(res.Body()), s.cfg.SIP.FrontendCodec)
	if err != nil {
		log.Printf("[sip] failed to parse answer SDP: %v", err)
		s.callMgr.Hangup(c.ID)
		return
	}
	remoteAddr := &net.UDPAddr{IP: net.ParseIP(remoteIP), Port: remotePort}

	// Store dialog info for BYE handling
	callIDVal := ""
	if h := sess.InviteRequest.CallID(); h != nil {
		callIDVal = h.Value()
	}
	s.mu.Lock()
	s.sipDialogs[c.ID] = &sipDialog{callIDHeader: callIDVal}
	s.mu.Unlock()

	backendCodec, err := call.NewBackendCodec(s.cfg.SIP.BackendCodec)
	if err != nil {
		log.Printf("[sip] invalid backend codec: %v", err)
		s.callMgr.Hangup(c.ID)
		return
	}

	// Start bridge
	if err := s.callMgr.StartBridge(c.ID, remoteAddr, codec, backendCodec); err != nil {
		log.Printf("[sip] failed to start bridge: %v", err)
		s.callMgr.Hangup(c.ID)
	}
}

// buildSDP generates an SDP body advertising the negotiated codec on our RTP port.
func (s *Server) buildSDP(c *call.Call, codec call.FrontendCodec) string {
	port := c.RTPPort()
	pt := codec.PayloadType()

	return fmt.Sprintf("v=0\r\n"+
		"o=streamcoreai 0 0 IN IP4 %s\r\n"+
		"s=StreamCoreAI SIP\r\n"+
		"c=IN IP4 %s\r\n"+
		"t=0 0\r\n"+
		"m=audio %d RTP/AVP %d\r\n"+
		"a=rtpmap:%d %s\r\n"+
		"a=ptime:20\r\n"+
		"a=sendrecv\r\n",
		s.externalIP, s.externalIP, port, pt, pt, codec.Rtpmap())
}

// parseSDPConnection extracts the connection IP, audio port, and verifies the configured FrontendCodec is offered in the SDP.
func parseSDPConnection(sdp string, frontendCodec string) (ip string, port int, codec call.FrontendCodec, err error) {
	expectedCodec, err := call.NewFrontendCodec(frontendCodec)
	if err != nil {
		return "", 0, nil, err
	}

	lines := strings.Split(sdp, "\n")
	var offeredPTs []string
	rtpmapPT := ""
	expectedName := strings.ToLower(expectedCodec.Name())

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "c=IN IP4 ") {
			parts := strings.Fields(line)
			if len(parts) >= 3 {
				ip = parts[2]
			}
		}
		if strings.HasPrefix(line, "m=audio ") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				port, err = strconv.Atoi(parts[1])
				if err != nil {
					return "", 0, nil, fmt.Errorf("parse audio port: %w", err)
				}
			}
			if len(parts) >= 4 {
				offeredPTs = parts[3:]
			}
		}
		if strings.HasPrefix(line, "a=rtpmap:") {
			// e.g. a=rtpmap:96 opus/48000/2
			rest := strings.TrimPrefix(line, "a=rtpmap:")
			parts := strings.Fields(rest)
			if len(parts) >= 2 {
				codecName := strings.ToLower(strings.SplitN(parts[1], "/", 2)[0])
				if codecName == expectedName {
					rtpmapPT = parts[0]
				}
			}
		}
	}

	if ip == "" {
		return "", 0, nil, fmt.Errorf("no c= line found in SDP")
	}
	if port == 0 {
		return "", 0, nil, fmt.Errorf("no m=audio line found in SDP")
	}

	targetPT := rtpmapPT
	if targetPT == "" && expectedName != "opus" {
		targetPT = strconv.Itoa(int(expectedCodec.PayloadType()))
	}

	if targetPT != "" {
		for _, ptStr := range offeredPTs {
			if ptStr == targetPT {
				if opusCodec, ok := expectedCodec.(*call.OpusFrontendCodec); ok {
					if pt, convErr := strconv.Atoi(targetPT); convErr == nil && pt >= 0 && pt <= 127 {
						opusCodec.SetPayloadType(uint8(pt))
					}
				}
				codec = expectedCodec
				break
			}
		}
	}

	if codec == nil {
		return "", 0, nil, fmt.Errorf("configured codec %s not offered in SDP", expectedCodec.Name())
	}
	return ip, port, codec, nil
}

// detectExternalIP returns the local machine's preferred outbound IP.
func detectExternalIP() (string, error) {
	// 阿里云公共 DNS
	conn, err := net.DialTimeout("udp4", "223.5.5.5:80", time.Second*5)
	if err != nil {
		return "", err
	}

	defer conn.Close()

	addr := conn.LocalAddr().(*net.UDPAddr)
	return addr.IP.String(), nil
}
