// Command onvifcheck runs the independent ONVIF conformance suite against a
// running device (MockCam or any other ONVIF camera).
//
//	go run ./cmd/onvifcheck -url http://127.0.0.1:8080 -user admin -pass secret
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"mockcam/internal/onvifcheck"
)

func main() {
	base := flag.String("url", env("MOCKCAM_URL", "http://127.0.0.1:8080"), "device base URL (scheme://host:port)")
	user := flag.String("user", env("MOCKCAM_USER", "admin"), "ONVIF user")
	pass := flag.String("pass", env("MOCKCAM_PASSWORD", ""), "ONVIF password")
	readOnly := flag.Bool("readonly", false, "skip checks that change device state (PTZ moves, presets); use this for real cameras")
	rtsp := flag.Bool("rtsp", false, "also send an RTSP DESCRIBE to the advertised stream URI")
	timeout := flag.Duration("timeout", 2*time.Minute, "overall timeout")
	flag.Parse()

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	suite := onvifcheck.NewSuite(onvifcheck.NewClient(*base, *user, *pass), onvifcheck.Options{ReadOnly: *readOnly, RTSP: *rtsp})
	pass1, fail, skipped := 0, 0, 0
	for _, r := range suite.Run(ctx) {
		switch {
		case r.Skipped != "":
			skipped++
			fmt.Printf("SKIP  %-8s %s (%s)\n", r.Group, r.Name, r.Skipped)
		case r.Err != nil:
			fail++
			fmt.Printf("FAIL  %-8s %s\n        -> %v\n", r.Group, r.Name, r.Err)
		default:
			pass1++
			fmt.Printf("ok    %-8s %s\n", r.Group, r.Name)
		}
	}
	fmt.Printf("\n%d passed, %d failed, %d skipped\n", pass1, fail, skipped)
	if fail > 0 {
		os.Exit(1)
	}
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
