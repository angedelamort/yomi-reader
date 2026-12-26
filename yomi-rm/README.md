# yomi-rm

Native reMarkable 1 client for [yomi-reader](../README.md). The tablet only
displays pre-rendered 1404×1872 grayscale screens; yomi prepares them via the
`/eink/...` API.

Design notes: [DESIGN.md](./DESIGN.md). Licensed under
[GPL-3.0](../LICENSE), same as the server.

## Server (already in this repo)

Yomi exposes:

| Route | Purpose |
|---|---|
| `GET /eink/series?tab=browse&offset=0&limit=200` | paginated Recents, Updates, or Browse catalog + reading mode |
| `GET /eink/covers/{seriesId}` | series cover |
| `GET /eink/series/{id}/chapters` | chapters + read/last screen |
| `PUT /eink/series/{id}/reader-mode` | `{readerMode}` shared with the web reader |
| `GET /eink/chapters/{id}/screens?mode=auto&fit=page&rotate=auto` | `{count, readerMode, format, landscapeScreens}` (builds cache for the layout) |
| `GET /eink/chapters/{id}/screens/{n}?mode=rtl&fit=page&rotate=auto` | JPEG screen for the layout |
| `PUT /eink/chapters/{id}/progress` | `{screen, completed}` |

Auth: session cookie or **HTTP Basic** (same as OPDS). With Plex browser auth,
create a local password user for the tablet (Admin → Users); Basic is accepted
on `/eink` and `/opds` only. Or run with `AUTH_PROVIDER=mock` on the LAN.

Screens are cached by chapter and layout under `DATA_PATH/cache/eink/`.
Omit `fit=page` to use normal reading-mode behavior. Whole-page fit scales the entire original image into the screen, including landscape spreads.
Add `rotate=auto` to fit wide source images into a landscape canvas and receive their zero-based screen indices in `landscapeScreens`. Portrait pages keep their normal dimensions. Webtoon panel cuts remain vertical with whole-page fit off.
Update the Yomi server alongside the tablet binary to enable the cover and reading-mode routes.

## Install on rM1 (USB SSH)

Layout on the tablet (all under the large `/home` partition):

| Path | Role |
|---|---|
| `/home/root/apps/yomi-rm` | binary (remux-friendly `~/apps`) |
| `/home/root/.config/yomi-rm/config.json` | settings |
| `/home/root/.cache/yomi-rm/` | on-device screen cache |

Do **not** install on `/` — the rootfs is ~228 MB and nearly full; `/home` has gigabytes free.

### 1. Download or build

Download [yomi-rm-linux-armv7](https://github.com/angedelamort/yomi-reader/releases/latest/download/yomi-rm-linux-armv7) from the latest GitHub release and save it as `dist/yomi-rm`.

To build from source (from the repo root):

```bash
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/yomi-rm ./cmd/yomi-rm
```

PowerShell:

```powershell
$env:GOOS="linux"; $env:GOARCH="arm"; $env:GOARM="7"; $env:CGO_ENABLED="0"
go build -ldflags="-s -w" -o dist/yomi-rm ./cmd/yomi-rm
```

### 2. Copy binary + create dirs

Password: Settings → Help → Copyrights and licenses. USB address is `10.11.99.1`.

```bash
ssh root@10.11.99.1 "mkdir -p /home/root/apps /home/root/.config/yomi-rm /home/root/.cache/yomi-rm"
scp dist/yomi-rm root@10.11.99.1:/home/root/apps/yomi-rm
ssh root@10.11.99.1 "chmod +x /home/root/apps/yomi-rm"
```

### 3. Config

Prefer the **in-app Settings** screen (Library → Home, or the **Settings** button in the top right). Set **Server URL**, username, password, then **Save & connect**. Values are written to:

`/home/root/.config/yomi-rm/config.json`

Optional seed file (then change anytime in Settings):

```bash
scp yomi-rm/config.example.json root@10.11.99.1:/home/root/.config/yomi-rm/config.json
```

```json
{
  "server_url": "http://192.168.1.10:8098",
  "proxy_url": "",
  "username": "dev",
  "password": "dev",
  "full_refresh_every": 6,
  "invert_buttons": false,
  "fit_whole_page": false,
  "auto_rotate_spreads": false,
  "contrast": 0
}
```

Use your PC’s LAN IP (or `http://10.11.99.4:8098` over USB). First launch with an empty/missing URL opens Settings automatically.

## Run on device

### Home-button launcher (reMarkable 1)

Install the two systemd units and the launcher binary to open Yomi without SSH.
From the repository root:

```bash
GOOS=linux GOARCH=arm GOARM=7 CGO_ENABLED=0 go build -ldflags="-s -w" -o dist/yomi-rm-launcher ./cmd/yomi-rm-launcher
scp dist/yomi-rm-launcher root@10.11.99.1:/home/root/apps/yomi-rm-launcher
scp yomi-rm/launcher/*.service root@10.11.99.1:/etc/systemd/system/
ssh root@10.11.99.1 'chmod +x /home/root/apps/yomi-rm-launcher && systemctl daemon-reload && systemctl enable --now yomi-rm-launcher.service'
```

Hold the middle Home button for three seconds and release to start Yomi. Tap Exit in the Library or Exit Yomi in Settings to return to the normal reMarkable interface. Holding Home again also exits, including when Yomi is unresponsive. A short Home press still navigates within the active app. Yomi's service restores the stock interface even if the reader crashes. The stock interface may briefly show its startup screen while it loads.

**Power and sleep:** release the power button while using Yomi to return to the stock interface. Once My Files is visible, press Power again to sleep normally. Yomi also exits after ten minutes without a tap or button press, allowing the stock interface to manage automatic sleep and wake. If the system is suspended through systemd, the reader service is stopped before sleep. Open Yomi again after waking and use **Resume** for the last saved reading position.

When an upgrade includes launcher or service changes, rebuild and replace **both** binaries and the service files. Stop Yomi and its launcher before copying the new binaries, then reload systemd and start the launcher:

```bash
ssh root@10.11.99.1 'systemctl stop yomi-rm-launcher.service yomi-rm.service'
scp dist/yomi-rm dist/yomi-rm-launcher root@10.11.99.1:/home/root/apps/
scp yomi-rm/launcher/*.service root@10.11.99.1:/etc/systemd/system/
ssh root@10.11.99.1 'chmod +x /home/root/apps/yomi-rm /home/root/apps/yomi-rm-launcher && systemctl daemon-reload && systemctl enable --now yomi-rm-launcher.service'
```

To diagnose a failed handoff over USB SSH, check the uptime and service journal:

```sh
uptime
journalctl -b -u yomi-rm.service -u yomi-rm-launcher.service -u xochitl.service --no-pager -n 100
```

To restore the stock interface manually:

```sh
systemctl stop yomi-rm.service
systemctl reset-failed xochitl.service
systemctl start xochitl.service
```

To launch from My Files, create a dedicated Yomi Reader document and put its full `.metadata` path (under `/home/root/.local/share/remarkable/xochitl/`) in `/home/root/.config/yomi-rm/launcher-notebook`. Restart `yomi-rm-launcher.service`. The launcher detects when that exact document is opened in the stock reader. Exit returns to My Files so the same shortcut can be opened again.

### In-app updates

Open **Settings** and tap **Check for update**. Yomi checks the latest stable
GitHub release for the reMarkable binary and compares its tag to the installed
version. If a newer release is available, tap **Install & restart**. The tablet
needs internet access to GitHub. The download is verified against GitHub's
SHA-256 asset digest before replacing the binary, and Yomi restarts with your
saved settings and reading progress. The previous executable is retained at
`/home/root/apps/yomi-rm.previous`.

Install a version with this feature once over SSH if your current binary
predates it. Each tagged GitHub release embeds its own version. For a local
build, use `-X yomi-reader/yomirm/update.Version=v0.2.1-dev` in the Go linker
flags (substitute the latest tag you built from) to check for subsequent
releases. Builds without a version report `dev` and can explicitly install the
latest release.
Launcher and systemd service changes still use the manual upgrade procedure
above.

### SSH launch

USB SSH (`ssh root@10.11.99.1`), then:

```sh
systemctl start yomi-rm.service
# Return to My Files:
systemctl stop yomi-rm.service
```

For framebuffer development without the launcher installed, run `/home/root/apps/yomi-rm` directly. Ctrl-C returns to the stock interface; using the service provides systemd's crash recovery and sleep handling.

Useful flags:

- `-test-pattern` — grayscale bands + checker, then exit (validates fb/ioctl)
- `-no-xochitl` — skip stop/start (host stub, or xochitl already stopped)
- `-config /path/to.json`

## Navigation

- The Library displays nine covers per page. Recents shows the series you have read, Updates shows the latest updated series, and Browse shows the alphabetical catalog. Turn pages with Previous / Next or the physical left and right buttons.
- Tap a cover for the series page, where Resume shows the saved chapter and page. Start over begins the first chapter, and Last chapter begins the final chapter. Tap any chapter number to open it.
- Select a reading mode on the series page. Auto fit detects ordinary manga pages or tall webtoon strips. Left-to-right and right-to-left open paged manga in the corresponding direction. Vertical fits individual pages, while Webtoon uses the server's panel-aware cuts.
- Tap the left or right third of the reader in horizontal modes, or the top or bottom third in vertical and webtoon modes, to turn pages. Tap the middle for the reader controls, page scrubber, chapter navigation, and reading-mode buttons. Tap Close or the middle again to return to full-screen reading.
- Use the **Contrast** minus and plus buttons in the reader controls to soften or strengthen grayscale midtones. Normal is the default, with two levels in either direction. The preference is saved on the tablet and applies locally to cached and upcoming reading pages.
- Enable Whole page in the reader controls to fit every source image in its entirety with your selected reading direction. This preference is saved on the tablet.
- Enable Auto-rotate beside Whole page to display double-page spreads sideways. Turn the tablet counterclockwise to read them with the page, controls and touch zones in landscape. Portrait pages return to the normal orientation. This preference is also saved on the tablet.
- The physical Home button returns to the series page or Library.

While reading, the client asks the server to prepare the next chapter and prepares the next three pages as RGB565 framebuffer buffers in the background, including landscape rotation and pages across chapter boundaries. The in-memory cache holds four decoded screens (about 20 MiB on a reMarkable 1), and downloaded JPEGs remain available in the disk cache.

## Host dry-run (Windows/macOS/Linux)

```bash
go run ./cmd/yomi-rm -no-xochitl -config ./yomi-rm/config.example.json
```

Framebuffer frames are written as PNGs under `yomi-rm-fb-out/`.
Stdin keys: `l`/`r` turn pages, `h` home/back (Settings on Library), `s` Settings, `o`/Enter confirm or toggle the reader controls, `tap X Y` tap screen coordinates, `power` simulate the power-button exit, `q` quit.

## Layout

| Path | Role |
|---|---|
| `cmd/yomi-rm` | entrypoint |
| `yomirm/fb` | `/dev/fb0` mmap + MXCFB refresh (linux) / PNG stub |
| `yomirm/input` | evdev buttons + touch (linux) / stdin stub |
| `yomirm/api` | `/eink` HTTP client |
| `yomirm/cache` | on-device JPEG + RGB565 ring |
| `yomirm/ui` | series → chapters → reader |
| `library/eink*.go` | server pipeline + routes |
