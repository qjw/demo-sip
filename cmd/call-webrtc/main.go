package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/qjw/demo-sip/pkg/call"
	"github.com/qjw/demo-sip/pkg/config"
	"github.com/qjw/demo-sip/pkg/server"
)

func main() {
	webrtcURL := flag.String("webrtc", "http://127.0.0.1:8080/offer", "WebRTC server offer URL")
	flag.Parse()

	ctx := context.Background()
	sipConfig := &config.SIPConfig{
		ListenAddr:    "0.0.0.0:5060",
		RTPPortMin:    16000,
		RTPPortMax:    16010,
		FrontendCodec: "OPUS",
		BackendCodec:  "OPUS",
	}
	userConfig := &config.UserConfig{
		Users: map[string]string{
			"user": "123456",
		},
	}
	cfg := &config.Config{SIP: sipConfig, User: userConfig}

	callMgr := call.NewManager(sipConfig.RTPPortMin, sipConfig.RTPPortMax)
	callMgr.SetMediaBackendFactory(func() (call.MediaBackend, error) {
		return call.NewWebRTCBackend(*webrtcURL)
	})

	sipSrv, err := server.NewSipServer(cfg, callMgr)
	if err != nil {
		log.Fatalf("failed to create SIP server: %v", err)
	}

	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()

	log.Printf("SIP server starting (WebRTC backend: %s)...", *webrtcURL)
	if err := sipSrv.ListenAndServe(ctx); err != nil {
		log.Printf("[sip] server stopped: %v", err)
	}

	log.Println("shutdown complete")
}
