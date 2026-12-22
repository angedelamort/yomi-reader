package ui

import (
	"bytes"
	"fmt"
	"image"
	"strings"

	"yomi-reader/yomirm/config"
	"yomi-reader/yomirm/fb"
	"yomi-reader/yomirm/input"
	"yomi-reader/yomirm/update"
)

type settingsField int

const (
	fieldServer settingsField = iota
	fieldUser
	fieldPass
	fieldSave
	fieldCheckUpdate
	fieldInstallUpdate
	fieldBack
	fieldExit
	settingsFieldCount
)

type kbPage int

const (
	kbLetters kbPage = iota
	kbSymbols
)

const (
	kbActionH = 90
	kbRowH    = 100
	kbBottom  = 40
)

// openSettings shows the connection settings screen.
func (a *App) openSettings(fromError string) {
	a.settingsMsg = fromError
	a.updateMsg = ""
	a.availableUpdate = nil
	a.settingsSel = fieldServer
	a.view = viewSettings
	a.drawSettings()
}

func (a *App) handleSettings(e input.Event) error {
	switch e.Kind {
	case input.KeyHome:
		return a.leaveSettings(false)
	case input.KeyLeft:
		if a.settingsSel > 0 {
			a.settingsSel--
			a.drawSettings()
		}
	case input.KeyRight:
		if a.settingsSel+1 < settingsFieldCount {
			a.settingsSel++
			a.drawSettings()
		}
	case input.Confirm:
		return a.activateSettings()
	case input.Tap:
		if f := a.hitSettingsRow(e.Y); f >= 0 {
			a.settingsSel = settingsField(f)
			return a.activateSettings()
		}
	}
	return nil
}

func (a *App) hitSettingsRow(y int) int {
	if y < settingsTop {
		return -1
	}
	idx := (y - settingsTop) / settingsRowH
	if idx < 0 || idx >= int(settingsFieldCount) {
		return -1
	}
	return idx
}

func (a *App) activateSettings() error {
	switch a.settingsSel {
	case fieldServer:
		a.beginEdit("Server URL", a.cfg.ServerURL, false)
	case fieldUser:
		a.beginEdit("Username", a.cfg.Username, false)
	case fieldPass:
		a.beginEdit("Password", a.cfg.Password, true)
	case fieldSave:
		return a.saveAndConnect()
	case fieldCheckUpdate:
		a.checkUpdate()
	case fieldInstallUpdate:
		return a.installUpdate()
	case fieldBack:
		return a.leaveSettings(false)
	case fieldExit:
		return errExit
	}
	return nil
}

func (a *App) checkUpdate() {
	a.availableUpdate = nil
	a.updateMsg = "Checking GitHub for updates..."
	a.drawSettings()
	release, err := update.Check(a.ctx)
	switch {
	case err != nil:
		a.updateMsg = err.Error()
	case release == nil:
		a.updateMsg = "Yomi is up to date."
	case !update.Supported():
		a.updateMsg = fmt.Sprintf("Release %s available. Install on the tablet.", release.Tag)
	default:
		a.availableUpdate = release
		a.updateMsg = fmt.Sprintf("Release %s available (%.1f MB). Tap Install & restart to update.", release.Tag, float64(release.Size)/(1<<20))
	}
	a.drawSettings()
}

func (a *App) installUpdate() error {
	release := a.availableUpdate
	if release == nil {
		return nil
	}
	a.availableUpdate = nil
	a.updateMsg = fmt.Sprintf("Downloading and verifying %s...", release.Tag)
	a.drawSettings()
	path, err := update.Install(a.ctx, release)
	if err != nil {
		a.updateMsg = fmt.Sprintf("Update failed: %v", err)
		a.drawSettings()
		return nil
	}
	if a.ctx.Err() != nil {
		return nil
	}
	a.updateMsg = "Update installed. Restarting Yomi..."
	a.drawSettings()
	return &update.RestartRequired{Path: path}
}

func (a *App) leaveSettings(connected bool) error {
	a.view = viewSeries
	a.settingsMsg = ""
	if connected || len(a.series) > 0 {
		a.drawSeries()
		return nil
	}
	if a.cfg.ServerURL == "" {
		a.showError(fmt.Errorf("set Server URL in Settings, then Save & connect"))
		return nil
	}
	a.drawSeries()
	return nil
}

func (a *App) saveAndConnect() error {
	if err := config.Save(a.cfgPath, a.cfg); err != nil {
		a.settingsMsg = err.Error()
		a.drawSettings()
		return nil
	}
	if err := a.client.Configure(a.cfg.ServerURL, a.cfg.ProxyURL, a.cfg.Username, a.cfg.Password); err != nil {
		a.settingsMsg = err.Error()
		a.drawSettings()
		return nil
	}
	a.settingsMsg = "Connecting…"
	a.drawSettings()
	if err := a.loadSeries(); err != nil {
		a.settingsMsg = err.Error()
		a.drawSettings()
		return nil
	}
	a.settingsMsg = ""
	a.view = viewSeries
	a.drawSeries()
	return nil
}

func (a *App) drawSettings() {
	img := newCanvas(a.w, a.h)
	drawCenteredTitle(img, 56, "Settings", colBlack)
	drawString(img, 40, 110, "Yomi server — tap a field to edit", colDark)
	maxChars := charsPerLine(a.w, fontScaleBody)
	if a.settingsMsg != "" {
		for i, line := range wrap(a.settingsMsg, maxChars) {
			drawString(img, 40, 145+i*(glyphH*fontScaleBody+8), line, colBlack)
		}
	}

	updateValue := ""
	if a.availableUpdate != nil {
		updateValue = a.availableUpdate.Tag
	}
	rows := []struct {
		label string
		value string
	}{
		{"Server URL", a.cfg.ServerURL},
		{"Username", a.cfg.Username},
		{"Password", maskSecret(a.cfg.Password)},
		{"Save & connect", ""},
		{"Check for update", ""},
		{"Install & restart", updateValue},
		{"Back", ""},
		{"Exit Yomi", ""},
	}
	for i, row := range rows {
		y0 := settingsTop + i*settingsRowH
		yMid := y0 + settingsRowH*2/3
		line := row.label
		if row.value != "" {
			line = fmt.Sprintf("%s: %s", row.label, truncate(row.value, maxChars-len(row.label)-4))
		}
		if settingsField(i) == a.settingsSel {
			fillRect(img, image.Rect(16, y0+6, a.w-16, y0+settingsRowH-6), colGray)
			line = "> " + line
		}
		color := colBlack
		if settingsField(i) == fieldInstallUpdate && a.availableUpdate == nil {
			color = colDark
		}
		drawString(img, 40, yMid, line, color)
	}
	updateTop := settingsTop + int(settingsFieldCount)*settingsRowH + 45
	drawString(img, 40, updateTop, "Yomi version: "+update.Version, colDark)
	for i, line := range wrap(a.updateMsg, maxChars) {
		y := updateTop + (i+1)*(glyphH*fontScaleBody+8)
		if y >= a.h-100 {
			break
		}
		drawString(img, 40, y, line, colBlack)
	}
	drawString(img, 40, a.h-50, "Home = back without reconnect", colDark)
	_ = a.drawFrame(img, true)
}

func maskSecret(s string) string {
	if s == "" {
		return "(empty)"
	}
	return strings.Repeat("*", min(12, len(s)))
}

func (a *App) beginEdit(title, initial string, secret bool) {
	a.editTitle = title
	a.editBuf = initial
	a.editSecret = secret
	a.kbPage = kbLetters
	a.kbShift = false
	a.kbFrame = nil
	a.view = viewKeyboard
	a.drawKeyboard()
}

func (a *App) handleKeyboard(e input.Event) error {
	switch e.Kind {
	case input.KeyHome:
		a.kbFrame = nil
		a.view = viewSettings
		a.drawSettings()
	case input.KeyLeft:
		if len(a.editBuf) > 0 {
			a.editBuf = a.editBuf[:len(a.editBuf)-1]
			a.drawKeyboard()
		}
	case input.KeyRight:
		a.editBuf += " "
		a.drawKeyboard()
	case input.Confirm:
		a.commitEdit()
	case input.Tap:
		a.tapKeyboard(e.X, e.Y)
	}
	return nil
}

func (a *App) commitEdit() {
	switch a.editTitle {
	case "Server URL":
		a.cfg.ServerURL = strings.TrimSpace(a.editBuf)
	case "Username":
		a.cfg.Username = strings.TrimSpace(a.editBuf)
	case "Password":
		a.cfg.Password = a.editBuf
	}
	a.view = viewSettings
	a.kbFrame = nil
	a.drawSettings()
}

func (a *App) kbGeometry() (actionTop, keysTop int) {
	keysH := 3 * kbRowH
	keysTop = a.h - kbBottom - keysH
	actionTop = keysTop - kbActionH - 10
	return actionTop, keysTop
}

func (a *App) tapKeyboard(x, y int) {
	actionTop, keysTop := a.kbGeometry()
	if y >= actionTop && y < actionTop+kbActionH {
		w := a.w
		switch {
		case x < w/4:
			if len(a.editBuf) > 0 {
				a.editBuf = a.editBuf[:len(a.editBuf)-1]
			}
		case x < w/2:
			a.editBuf = ""
		case x < 3*w/4:
			if a.kbPage == kbLetters {
				a.kbPage = kbSymbols
			} else {
				a.kbPage = kbLetters
			}
		default:
			a.commitEdit()
			return
		}
		a.drawKeyboard()
		return
	}
	keys := a.keyboardRows()
	for r, row := range keys {
		ry := keysTop + r*kbRowH
		if y < ry || y >= ry+kbRowH {
			continue
		}
		n := len(row)
		if n == 0 {
			return
		}
		cell := a.w / n
		col := x / cell
		if col < 0 {
			col = 0
		}
		if col >= n {
			col = n - 1
		}
		key := row[col]
		switch key {
		case "SH":
			a.kbShift = !a.kbShift
		case "SP":
			a.editBuf += " "
		default:
			ch := key
			if a.kbPage == kbLetters && !a.kbShift {
				ch = strings.ToLower(ch)
			}
			a.editBuf += ch
			if a.kbShift && a.kbPage == kbLetters {
				a.kbShift = false
			}
		}
		a.drawKeyboard()
		return
	}
}

func (a *App) keyboardRows() [][]string {
	if a.kbPage == kbSymbols {
		return [][]string{
			{"1", "2", "3", "4", "5", "6", "7", "8", "9", "0"},
			{":", "/", ".", "-", "_", "@", "%", "?", "=", "&"},
			{"+", "#", "*", ",", ";", "!", "~", "[", "]", "SP"},
		}
	}
	letters := [][]string{
		{"Q", "W", "E", "R", "T", "Y", "U", "I", "O", "P"},
		{"A", "S", "D", "F", "G", "H", "J", "K", "L"},
		{"SH", "Z", "X", "C", "V", "B", "N", "M", "SP"},
	}
	if a.kbShift {
		return letters
	}
	return letters
}

func (a *App) drawKeyboard() {
	img := newCanvas(a.w, a.h)
	drawCenteredTitle(img, 56, a.editTitle, colBlack)
	shown := a.editBuf
	if a.editSecret && shown != "" {
		shown = strings.Repeat("*", len(a.editBuf))
	}
	if shown == "" {
		shown = "(empty)"
	}
	maxChars := charsPerLine(a.w, fontScaleBody)
	for i, line := range wrap(shown, maxChars) {
		drawString(img, 40, 110+i*(glyphH*fontScaleBody+10), line, colBlack)
	}

	actionTop, keysTop := a.kbGeometry()
	drawString(img, 40, actionTop-30, "Bksp / Clear / ABC-123 / Done", colDark)

	actions := []string{"Bksp", "Clear", "ABC/123", "Done"}
	aw := a.w / len(actions)
	for i, label := range actions {
		x0 := i * aw
		fillRect(img, image.Rect(x0+6, actionTop, x0+aw-6, actionTop+kbActionH-8), colGray)
		drawString(img, x0+24, actionTop+kbActionH*2/3, label, colBlack)
	}

	keys := a.keyboardRows()
	for r, row := range keys {
		n := len(row)
		cell := a.w / n
		for c, key := range row {
			x0 := c * cell
			y0 := keysTop + r*kbRowH
			fillRect(img, image.Rect(x0+4, y0+6, x0+cell-4, y0+kbRowH-6), colGray)
			label := key
			switch key {
			case "SH":
				label = "Shift"
			case "SP":
				label = "Space"
			default:
				if a.kbPage == kbLetters && !a.kbShift {
					label = strings.ToLower(key)
				}
			}
			lw := textWidth(label, fontScaleBody)
			drawString(img, x0+(cell-lw)/2, y0+kbRowH*2/3, label, colBlack)
		}
	}
	if a.kbFrame == nil {
		if a.drawFrame(img, true) == nil {
			a.kbFrame = img.Pix
		}
		return
	}
	// Refresh only rows whose pixels changed. Most edits affect a single
	// line of black text and can use the fast monochrome waveform.
	top, bottom := a.h, 0
	for y := 0; y < a.h; y++ {
		row := y * a.w
		if !bytes.Equal(img.Pix[row:row+a.w], a.kbFrame[row:row+a.w]) {
			top = min(top, y)
			bottom = y + 1
		}
	}
	if top >= bottom {
		return
	}
	top = top / 8 * 8
	bottom = min(a.h, (bottom+7)/8*8)
	waveform := uint32(fb.WaveformGC16)
	if bottom <= actionTop-50 {
		waveform = fb.WaveformDU
	}
	pixels := fb.GrayToRGB565(img.Pix[top*a.w:bottom*a.w], a.w, bottom-top)
	if a.drawRegion(image.Rect(0, top, a.w, bottom), pixels, waveform) == nil {
		a.kbFrame = img.Pix
	}
}
