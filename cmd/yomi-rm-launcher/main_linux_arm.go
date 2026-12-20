// Command yomi-rm-launcher toggles the tablet reader on a long Home-button press.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"yomi-reader/yomirm/input"
)

const service = "yomi-rm.service"

type readerRequest int

const (
	toggleReader readerRequest = iota
	startReader
	stopReader
)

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
	buttons := make(chan input.Kind, 4)
	inputErr := make(chan error, 1)
	go func() {
		inputErr <- input.WatchButtons(ctx, 3*time.Second, func(button input.Kind) {
			select {
			case buttons <- button:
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
		case button := <-buttons:
			if button == input.KeyPower {
				setReader(ctx, stopReader)
			} else {
				setReader(ctx, toggleReader)
			}
		case <-ticker.C:
			if notebook != nil && notebook.opened(ctx) {
				setReader(ctx, startReader)
			}
		}
	}
}

func activeState(ctx context.Context, unit string) (string, error) {
	output, err := exec.CommandContext(ctx, "systemctl", "show", "-p", "ActiveState", unit).Output()
	if err != nil {
		return "", err
	}
	state, ok := strings.CutPrefix(strings.TrimSpace(string(output)), "ActiveState=")
	if !ok {
		return "", fmt.Errorf("unexpected systemctl state: %q", output)
	}
	return state, nil
}

func setReader(ctx context.Context, request readerRequest) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	state, err := activeState(ctx, service)
	if err != nil {
		log.Printf("check reader service: %v", err)
		return
	}
	var action string
	switch state {
	case "active", "activating":
		if request == startReader {
			return
		}
		action = "stop"
	case "inactive", "failed":
		if request == stopReader {
			return
		}
		action = "start"
		// If Yomi is already open from an SSH session, let that session manage it.
		if exec.CommandContext(ctx, "pgrep", "-x", "yomi-rm").Run() == nil {
			log.Print("Yomi is already running outside the launcher service")
			return
		}
		// Wait for xochitl to finish starting after a previous reader exit.
		// In particular, never cancel a pending return-home transaction.
		if stockState, err := activeState(ctx, "xochitl.service"); err != nil || stockState != "active" {
			return
		}
	default:
		// A stop/reload is already in progress.
		return
	}
	if output, err := exec.CommandContext(ctx, "systemctl", action, service).CombinedOutput(); err != nil {
		log.Printf("%s reader: %v: %s", action, err, output)
	}
}
