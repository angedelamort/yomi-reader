// Command yomi-rm is the reMarkable 1 e-ink client for yomi-reader.
//
// Cross-compile for the tablet:
//
//	GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/yomi-rm ./cmd/yomi-rm
//	scp dist/yomi-rm root@10.11.99.1:/home/root/apps/yomi-rm
//
// On device (USB SSH): /home/root/apps/yomi-rm (stops/starts xochitl unless -no-xochitl).
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"syscall"

	"yomi-reader/yomirm/api"
	"yomi-reader/yomirm/cache"
	"yomi-reader/yomirm/config"
	"yomi-reader/yomirm/fb"
	"yomi-reader/yomirm/input"
	"yomi-reader/yomirm/ui"
)

func main() {
	cfgPath := flag.String("config", "", "path to config.json (default: ~/.config/yomi-rm/config.json)")
	fbPath := flag.String("fb", "/dev/fb0", "framebuffer device")
	testPattern := flag.Bool("test-pattern", false, "draw a test pattern and exit")
	noXochitl := flag.Bool("no-xochitl", false, "do not stop/start xochitl (host / already stopped)")
	flag.Parse()

	log.SetFlags(log.LstdFlags | log.Lshortfile)

	restored := false
	restore := func() {
		if restored || *noXochitl {
			return
		}
		restored = true
		if err := exec.Command("systemctl", "start", "xochitl").Run(); err != nil {
			log.Printf("warning: could not restart xochitl: %v", err)
		}
	}
	defer restore()

	if !*noXochitl {
		if err := exec.Command("systemctl", "stop", "xochitl").Run(); err != nil {
			log.Printf("warning: could not stop xochitl (continuing): %v", err)
		}
	}

	device, err := fb.Open(*fbPath)
	if err != nil {
		log.Fatalf("framebuffer: %v", err)
	}
	defer device.Close()

	if *testPattern {
		if err := drawTestPattern(device); err != nil {
			log.Fatalf("test pattern: %v", err)
		}
		fmt.Println("test pattern drawn")
		return
	}

	cfg, resolvedPath, err := config.LoadOrCreate(*cfgPath)
	if err != nil {
		log.Fatalf("config: %v", err)
	}

	client, err := api.New(cfg.ServerURL, cfg.ProxyURL, cfg.Username, cfg.Password)
	if err != nil {
		log.Fatalf("api client: %v", err)
	}

	store, err := cache.New(config.CacheDir(), 200<<20)
	if err != nil {
		log.Fatalf("cache: %v", err)
	}

	w, h := device.Size()
	inDev, err := input.Open(w, h)
	if err != nil {
		log.Fatalf("input: %v", err)
	}
	defer inDev.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	app := ui.New(cfg, resolvedPath, client, store, device, inDev)
	if err := app.Run(ctx); err != nil && err != context.Canceled {
		log.Printf("exit: %v", err)
	}
}

func drawTestPattern(device fb.Device) error {
	w, h := device.Size()
	pixels := make([]byte, w*h*2)
	for y := 0; y < h; y++ {
		band := uint8((y * 16) / h) // 0..15
		g := band * 17              // 0..255
		r := g >> 3
		v := g >> 2
		b := g >> 3
		pix := uint16(r)<<11 | uint16(v)<<5 | uint16(b)
		for x := 0; x < w; x++ {
			i := (y*w + x) * 2
			pixels[i] = byte(pix)
			pixels[i+1] = byte(pix >> 8)
		}
	}
	// Checker in the center for sharpness check.
	for y := h/2 - 40; y < h/2+40; y++ {
		for x := w/2 - 40; x < w/2+40; x++ {
			on := ((x / 8) + (y / 8))%2 == 0
			var pix uint16
			if on {
				pix = 0x0000
			} else {
				pix = 0xffff
			}
			i := (y*w + x) * 2
			pixels[i] = byte(pix)
			pixels[i+1] = byte(pix >> 8)
		}
	}
	return device.DrawRGB565(pixels, fb.WaveformGC16, true)
}
