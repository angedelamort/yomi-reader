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
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"yomi-reader/yomirm/api"
	"yomi-reader/yomirm/cache"
	"yomi-reader/yomirm/config"
	"yomi-reader/yomirm/fb"
	"yomi-reader/yomirm/input"
	"yomi-reader/yomirm/ui"
	"yomi-reader/yomirm/update"
)

func main() {
	cfgPath := flag.String("config", "", "path to config.json (default: ~/.config/yomi-rm/config.json)")
	fbPath := flag.String("fb", "/dev/fb0", "framebuffer device")
	testPattern := flag.Bool("test-pattern", false, "draw a test pattern and exit")
	noXochitl := flag.Bool("no-xochitl", false, "do not stop/start xochitl (host / already stopped)")
	flag.Parse()

	log.SetFlags(log.LstdFlags | log.Lshortfile)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err := run(ctx, *cfgPath, *fbPath, *testPattern, *noXochitl)
	var restart *update.RestartRequired
	if errors.As(err, &restart) {
		if ctx.Err() != nil {
			return
		}
		log.Printf("Restarting after update: %s", restart.Path)
		err = update.Restart(restart.Path)
	}
	if err != nil && err != context.Canceled {
		log.Fatal(err)
	}
}

func run(ctx context.Context, cfgPath, fbPath string, testPattern, noXochitl bool) error {
	if !noXochitl {
		// Register the handoff before stopping the stock interface. All error
		// paths unwind the reader's input and framebuffer before restoring it.
		defer func() {
			// Deliberate UI switches must not exhaust the stock service's
			// start limit and trigger the firmware's failure handler.
			if err := controlXochitl(context.Background(), "reset-failed"); err != nil {
				log.Printf("reset xochitl start counter: %v", err)
			}
			if err := controlXochitl(context.Background(), "start"); err != nil {
				log.Printf("restore xochitl: %v", err)
			}
		}()
		if err := controlXochitl(ctx, "stop"); err != nil {
			return fmt.Errorf("stop xochitl: %w", err)
		}
	}

	device, err := fb.Open(fbPath)
	if err != nil {
		return fmt.Errorf("framebuffer: %w", err)
	}
	defer func() {
		if err := device.Close(); err != nil {
			log.Printf("close framebuffer: %v", err)
		}
	}()

	if testPattern {
		if err := drawTestPattern(device); err != nil {
			return fmt.Errorf("test pattern: %w", err)
		}
		fmt.Println("test pattern drawn")
		return nil
	}

	cfg, resolvedPath, err := config.LoadOrCreate(cfgPath)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}

	client, err := api.New(cfg.ServerURL, cfg.ProxyURL, cfg.Username, cfg.Password)
	if err != nil {
		return fmt.Errorf("api client: %w", err)
	}

	store, err := cache.New(config.CacheDir(), 200<<20)
	if err != nil {
		return fmt.Errorf("cache: %w", err)
	}

	w, h := device.Size()
	inDev, err := input.Open(w, h)
	if err != nil {
		return fmt.Errorf("input: %w", err)
	}
	defer inDev.Close()

	app := ui.New(cfg, resolvedPath, client, store, device, inDev)
	return app.Run(ctx)
}

func controlXochitl(ctx context.Context, action string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	log.Printf("%s xochitl", action)
	return exec.CommandContext(ctx, "systemctl", action, "xochitl.service").Run()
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
			on := ((x/8)+(y/8))%2 == 0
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
