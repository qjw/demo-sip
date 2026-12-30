package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/qjw/demo-sip/pkg/call"
	"github.com/qjw/demo-sip/pkg/config"
	"github.com/qjw/demo-sip/pkg/server"
)

func main() {
	ctx := context.Background()
	sipConfig := &config.SIPConfig{
		ListenAddr:    "0.0.0.0:5060",
		RTPPortMin:    16000,
		RTPPortMax:    16010,
		FrontendCodec: "OPUS",
		BackendCodec:  "PCM16",
	}
	userConfig := &config.UserConfig{
		Users: map[string]string{
			"user": "123456",
		},
	}
	cfg := &config.Config{SIP: sipConfig, User: userConfig}
	// Create call manager with local speaker/mic audio backend (16kHz matching PCM16)
	callMgr := call.NewManager(sipConfig.RTPPortMin, sipConfig.RTPPortMax)
	callMgr.SetMediaBackendFactory(func() (call.MediaBackend, error) {
		return call.NewMalgoBackend(16000)
	})

	// Create SIP server
	sipSrv, err := server.NewSipServer(cfg, callMgr)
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
