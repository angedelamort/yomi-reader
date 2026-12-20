package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	notebookConfig = "/home/root/.config/yomi-rm/launcher-notebook"
	xochitlConfig  = "/home/root/.config/remarkable/xochitl.conf"
	documentDir    = "/home/root/.local/share/remarkable/xochitl"
)

type notebookLauncher struct {
	id    string
	armed bool
}

func loadNotebook() (*notebookLauncher, error) {
	data, err := os.ReadFile(notebookConfig)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	path := filepath.Clean(strings.TrimSpace(string(data)))
	if filepath.Dir(path) != documentDir || filepath.Ext(path) != ".metadata" {
		return nil, fmt.Errorf("invalid launcher document path")
	}
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return &notebookLauncher{id: strings.TrimSuffix(filepath.Base(path), ".metadata")}, nil
}

// opened observes only the stock reader's current document ID. LastOpen is set
// when a document opens and cleared when the user returns to My Files. A new
// opening can trigger the launcher as soon as the previous document is closed.
func (n *notebookLauncher) opened(ctx context.Context) bool {
	data, err := os.ReadFile(xochitlConfig)
	if err != nil || len(data) == 0 {
		return false
	}
	// The return-home helper clears LastOpen while xochitl is stopped.
	// Wait until the stock UI is running before arming the shortcut again.
	if !n.armed && !documentIsOpen(string(data), n.id) {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if state, err := activeState(ctx, "xochitl.service"); err != nil || state != "active" {
			return false
		}
	}
	return n.observe(string(data))
}

func (n *notebookLauncher) observe(settings string) bool {
	if documentIsOpen(settings, n.id) {
		wasArmed := n.armed
		n.armed = false
		return wasArmed
	}
	n.armed = true
	return false
}

func documentIsOpen(settings, id string) bool {
	for _, line := range strings.Split(settings, "\n") {
		if value, ok := strings.CutPrefix(line, "LastOpen="); ok {
			return strings.Contains(value, id)
		}
	}
	return false
}

// clearLauncherDocument closes only the Yomi shortcut in the stock reader's
// saved state before restarting xochitl. It must never edit a running xochitl's
// settings or change the last-opened document for an unrelated book.
func clearLauncherDocument() error {
	notebook, err := loadNotebook()
	if err != nil || notebook == nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	state, err := activeState(ctx, "xochitl.service")
	if err != nil {
		return err
	}
	if state != "inactive" && state != "failed" {
		return nil
	}
	info, err := os.Lstat(xochitlConfig)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("xochitl settings are not a regular file")
	}
	data, err := os.ReadFile(xochitlConfig)
	if err != nil {
		return err
	}
	updated, changed := closeDocument(string(data), notebook.id)
	if !changed {
		return nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(xochitlConfig), ".yomi-return-home-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if _, err := tmp.WriteString(updated); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), xochitlConfig)
}

func closeDocument(settings, id string) (string, bool) {
	if !documentIsOpen(settings, id) {
		return settings, false
	}
	lines := strings.Split(settings, "\n")
	for i, line := range lines {
		if strings.HasPrefix(line, "LastOpen=") {
			lines[i] = "LastOpen="
			if strings.HasSuffix(line, "\r") {
				lines[i] += "\r"
			}
			break
		}
	}
	return strings.Join(lines, "\n"), true
}
