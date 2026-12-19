// Command yomi-rm-launcher toggles the tablet reader on a long Home-button press.
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
	"time"

	"yomi-reader/yomirm/input"
)

const service = "yomi-rm.service"

func main() {
	if len(os.Args) == 2 && os.Args[1] == "return-home" {
		if err := clearLauncherDocument(); err != nil {
			log.Printf("return to My Files: %v", err)
		}
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Print("Yomi launcher ready: hold Home for three seconds and release")
	notebook, err := loadNotebook()
	if err != nil {
		log.Printf("notebook launcher disabled: %v", err)
	}
	if notebook != nil {
		log.Print("Yomi notebook launcher ready")
	}
	home := make(chan struct{}, 1)
	inputErr := make(chan error, 1)
	go func() {
		inputErr <- input.WatchHomeHold(ctx, 3*time.Second, func() {
			select {
			case home <- struct{}{}:
			case <-ctx.Done():
			}
		})
	}()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case err := <-inputErr:
			if err != nil && ctx.Err() == nil {
				log.Fatal(err)
			}
			return
		case <-home:
			setReader(false)
		case <-ticker.C:
			if notebook != nil && notebook.opened() {
				setReader(true)
			}
		}
	}
}

func setReader(startOnly bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	err := exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", service).Run()
	action := "stop"
	if err == nil && startOnly {
		return
	}
	if err != nil {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 3 {
			log.Printf("check reader service: %v", err)
			return
		}
		action = "start"
		// If Yomi is already open from an SSH session, let that session manage it.
		if exec.CommandContext(ctx, "pgrep", "-x", "yomi-rm").Run() == nil {
			log.Print("Yomi is already running outside the launcher service")
			return
		}
		if startOnly && exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", "xochitl.service").Run() != nil {
			return
		}
	}
	if output, err := exec.CommandContext(ctx, "systemctl", action, service).CombinedOutput(); err != nil {
		log.Printf("%s reader: %v: %s", action, err, output)
	}
}
