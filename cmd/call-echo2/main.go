package main

import (
	"context"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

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
	// Create call manager
	callMgr := call.NewManager(sipConfig.RTPPortMin, sipConfig.RTPPortMax)

	// Create SIP server
	sipSrv, err := server.NewSipServer(cfg, callMgr)
	if err != nil {
		log.Fatalf("failed to create SIP server: %v", err)
	}

	// Setup graceful shutdown
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// Wait for "user" to register, then initiate outbound call
	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				c, err := sipSrv.MakeCall(ctx, "user")
				if err != nil {
					continue
				}
				log.Printf("[main] outbound call initiated to user, callID=%s", c.ID)
				return
			}
		}
	}()

	// Start SIP server (blocks until context is cancelled)
	log.Println("SIP server starting...")
	if err := sipSrv.ListenAndServe(ctx); err != nil {
		log.Printf("[sip] server stopped: %v", err)
	}

	log.Println("shutdown complete")
}
