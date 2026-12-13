// Command mockcam runs the virtual network camera: RTSP fan-out, ONVIF
// Profile S / T services, the web dashboard / REST API and the MCP server.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"

	"mockcam/internal/auth"
	"mockcam/internal/camera"
	"mockcam/internal/config"
	"mockcam/internal/frames"
	"mockcam/internal/logger"
	"mockcam/internal/mcpserver"
	"mockcam/internal/onvif"
	"mockcam/internal/rtsp"
	"mockcam/internal/supervisor"
	"mockcam/internal/timesignal"
	"mockcam/internal/web"
)

func main() {
	configPathFlag := flag.String("config", "", "Path to settings.json (default: /config/settings.json or $CONFIG_PATH)")
	mcpStdio := flag.Bool("mcp-stdio", false, "Serve the Model Context Protocol on stdin/stdout (logs go to stderr); the camera keeps running until the MCP client disconnects")
	flag.Parse()

	if *mcpStdio {
		// stdout belongs to the MCP transport; keep every log line off it.
		log.SetOutput(os.Stderr)
	}

	configPath := *configPathFlag
	if configPath == "" {
		configPath = config.GetDefaultPath()
	}

	logger.Infof("mockcam", "Initializing MockCam v%s virtual network camera...", config.AppVersion)
	logger.Infof("mockcam", "Using config file: %s", configPath)

	// 1. Load configuration
	info, statErr := os.Stat(configPath)
	firstRun := os.IsNotExist(statErr) || (statErr == nil && info.Size() == 0)
	cfgMgr, err := config.NewManager(configPath)
	if err != nil {
		log.Fatalf("[mockcam] Failed to load configuration: %v", err)
	}
	if firstRun {
		user, password, err := cfgMgr.InitCredentials()
		if err != nil {
			log.Fatalf("[mockcam] Failed to set initial credentials: %v", err)
		}
		if password != "" {
			// Deliberately log.Printf only: the dashboard log buffer must not hold it.
			log.Printf("[mockcam] ============================================================")
			log.Printf("[mockcam]  First run. Sign in with  user: %s  password: %s", user, password)
			log.Printf("[mockcam]  Change it in the dashboard. It is stored in %s", configPath)
			log.Printf("[mockcam] ============================================================")
		}
	}
	cfg := cfgMgr.Get()
	if cfg.Server.AuthPass == config.FactoryPassword {
		log.Printf("[mockcam] WARNING: the factory password is in use. Change it before exposing MockCam on a network.")
	}
	if err := config.Validate(cfg); err != nil {
		log.Printf("[mockcam] Warning: configuration has problems (fix them in the Web UI): %v", err)
	}

	// Configure initial log level
	if cfg.Server.LogLevel != "" {
		logger.GlobalLogger.SetMinLevel(logger.LogLevel(strings.ToUpper(cfg.Server.LogLevel)))
	}

	logger.Infof("mockcam", "Configuration loaded: %d profiles configured, model=%s",
		len(cfg.Profiles), cfg.Server.DeviceInfo.Model)

	// 2. Initialize Authentication & PTZ
	authenticator := auth.NewAuthenticator(cfgMgr)
	ptzController := onvif.NewPTZController(cfgMgr)

	// 3. Initialize RTSP Server
	rtspServer := rtsp.NewServer(cfgMgr, authenticator)
	if err := rtspServer.Start(); err != nil {
		log.Fatalf("[mockcam] Failed to start RTSP server: %v", err)
	}

	// 4. Initialize Supervisor (FFmpeg workers) with the JPEG preview sink
	frameStore := frames.NewStore()
	superv := supervisor.NewSupervisor(cfgMgr, supervisor.WithFrameSink(frameStore),
		supervisor.WithFeatures(ffmpegFeatures()),
		supervisor.WithView(func() supervisor.View {
			pan, tilt, zoom, _ := ptzController.GetStatus()
			return supervisor.View{Enabled: cfgMgr.Get().PTZ.Enabled, Pan: pan, Tilt: tilt, Zoom: zoom}
		}))
	ptzController.AddListener(func(_, _, _ float64) { superv.SyncPTZ() })
	if err := superv.Start(); err != nil {
		log.Fatalf("[mockcam] Failed to start FFmpeg supervisor: %v", err)
	}

	// 5. Initialize ONVIF SOAP & WS-Discovery
	onvifServer := onvif.NewServer(cfgMgr, authenticator, ptzController)
	discoveryServer := onvif.NewDiscoveryServer(cfgMgr)
	onvifServer.SetAnnouncer(discoveryServer.Announce)
	if err := discoveryServer.Start(); err != nil {
		log.Printf("[mockcam] Warning: WS-Discovery multicast start failed: %v", err)
	}

	// 6. Application core shared by the REST API, WebSocket and MCP
	core := camera.New(cfgMgr, superv, rtspServer, ptzController, frameStore, logger.GlobalLogger)
	core.SetEvents(onvifServer.Events())
	onvifServer.SetBackend(core)
	mcpSrv := mcpserver.New(core)

	// ONVIF metadata stream and simulated motion alarms
	deviceCtx, stopDevice := context.WithCancel(context.Background())
	defer stopDevice()
	onvifServer.StartMetadata(deviceCtx, rtspServer.WriteMetadata)
	motionDone := make(chan struct{})
	go func() {
		defer close(motionDone)
		core.RunMotionSimulator(deviceCtx, 10*time.Second, 20*time.Second)
	}()

	// 7. Web Server (UI, API, WebSocket, ONVIF SOAP routes, MCP over HTTP)
	webServer := web.NewServerWith(core, authenticator, onvifServer, timesignal.NewService())
	webServer.Mount("/mcp", mcpserver.Handler(mcpSrv))
	if err := webServer.Start(); err != nil {
		log.Fatalf("[mockcam] Failed to start Web server: %v", err)
	}

	log.Printf("[mockcam] MockCam running successfully.")
	log.Printf("[mockcam]   - Web Dashboard: http://localhost:%d", cfg.Server.HTTPPort)
	log.Printf("[mockcam]   - API Reference: http://localhost:%d/api/docs", cfg.Server.HTTPPort)
	log.Printf("[mockcam]   - MCP endpoint:  http://localhost:%d/mcp", cfg.Server.HTTPPort)
	log.Printf("[mockcam]   - RTSP Streaming: rtsp://localhost:%d/live/{token}", cfg.Server.RTSPPort)
	log.Printf("[mockcam]   - ONVIF Discovery: UDP 239.255.255.250:%d", cfg.Server.ONVIFPort)

	// 8. Wait for an OS signal, or — in stdio mode — for the MCP client to go away.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if *mcpStdio {
		log.Printf("[mockcam] Serving MCP on stdio; shutting down when the client disconnects")
		if err := mcpserver.RunStdio(ctx, mcpSrv); err != nil && ctx.Err() == nil {
			log.Printf("[mockcam] MCP stdio session ended: %v", err)
		}
	} else {
		<-ctx.Done()
	}
	log.Printf("[mockcam] Shutting down gracefully...")

	// Graceful teardown
	discoveryServer.Close()
	stopDevice()
	<-motionDone
	onvifServer.Close() // ends event subscriptions and long polls
	_ = webServer.Close()
	superv.StopAll()
	rtspServer.Close()
	_ = cfgMgr.Save()

	log.Println("[mockcam] MockCam stopped.")
}

// ffmpegFeatures probes the FFmpeg on PATH, because builds differ between the
// container image and desktop packages.
func ffmpegFeatures() supervisor.Features {
	list := func(what string) string {
		out, err := exec.Command("ffmpeg", "-hide_banner", what).Output()
		if err != nil {
			return ""
		}
		return string(out)
	}
	encoders := list("-encoders")
	// Release builds report "ffmpeg version 7.1.1" or "n8.0"; development
	// snapshots ("N-...") do not match and are assumed to be current.
	major := 0
	if m := regexp.MustCompile(`ffmpeg version n?(\d+)\.`).FindStringSubmatch(list("-version")); m != nil {
		major, _ = strconv.Atoi(m[1])
	}
	return supervisor.Features{
		NoAV1RTP: major > 0 && major < 8,
		ZScale:   strings.Contains(list("-filters"), " zscale "),
		AOMAV1:   !strings.Contains(encoders, " libsvtav1 ") && strings.Contains(encoders, " libaom-av1 "),
	}
}
