package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/qjw/demo-sip/pkg/call"
)

func main() {
	ctx := context.Background()
	sipConfig := &SIPConfig{
		ListenAddr:    "0.0.0.0:5060",
		RTPPortMin:    16000,
		RTPPortMax:    16010,
		FrontendCodec: "OPUS",
		BackendCodec:  "PCM16",
	}
	cfg := &Config{SIP: sipConfig}
	// Create call manager
	callMgr := call.NewManager(sipConfig.RTPPortMin, sipConfig.RTPPortMax)

	// Create SIP server
	sipSrv, err := NewSipServer(cfg, callMgr)
	if err != nil {
		log.Fatalf("failed to create SIP server: %v", err)
	}

	// Setup graceful shutdown
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// Start SIP server (blocks until context is cancelled)
	log.Println("SIP server starting...")
	if err := sipSrv.ListenAndServe(ctx); err != nil {
		log.Printf("[sip] server stopped: %v", err)
	}

	log.Println("shutdown complete")
}
