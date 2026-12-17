# OhMyGPT Vela

*Languages: [English](./README.md) · [简体中文](./README.zh-CN.md) · [繁體中文](./README.zh-TW.md) · [日本語](./README.ja.md) · [한국어](./README.ko.md) · [Русский](./README.ru.md)*

A lightweight local proxy that automatically routes your [OhMyGPT](https://www.ohmygpt.com) API requests through the fastest, most stable server for your network.

- **Smart routing by request size** — continuously measures latency, upload speed, and streaming stability, so quick chat prompts and large context uploads each take their fastest route.
- **No duplicate requests or double billing** — if an endpoint fails before a request goes out, Vela switches immediately; once a request has been sent, it is never resent to another server.
- **Transparent pass-through** — your apps keep their own API keys, and Vela forwards requests untouched.
- **Interactive dashboard** — live request timing, endpoint speeds, copy-ready setup snippets, and 6 built-in languages (`English`, `简体中文`, `繁體中文`, `日本語`, `한국어`, `Русский`).

## Quick Start

Requires Node.js 18 or later. Works on macOS, Linux, and Windows:

```sh
npx omgvela@latest
```

On first launch, a short wizard walks you through choosing a language, deciding whether to run in the background or just in this terminal, and picking a local port (default `22333`). You can skip the API key step unless your OhMyGPT account has private endpoints.

If Vela is already running, `npx omgvela@latest` opens its live dashboard.

### Connect your apps

Point your app's API base URL to Vela and keep your OhMyGPT API key in the app as usual:

| App / SDK | Base URL / Environment variable |
| --- | --- |
| OpenAI SDK & compatible apps | `OPENAI_BASE_URL=http://127.0.0.1:22333/v1` |
| Anthropic SDK / Claude Code | `ANTHROPIC_BASE_URL=http://127.0.0.1:22333` *(without `/v1`)* |
| Google Gemini SDK | `GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:22333` |
| OpenAI Codex | `base_url = "http://127.0.0.1:22333/v1"` |

> Tip: In the dashboard's **Overview** tab, press `s` to switch between ready-to-paste snippets (including PowerShell and `~/.codex/config.toml`) and `y` to copy.

## Run in the background

To keep Vela running after you close the terminal, press `q` in a foreground session and choose **Install as service**, or manage it directly from the command line:

| Task | Command |
| --- | --- |
| Install and start background service | `npx omgvela@latest service install` |
| Open the dashboard | `npx omgvela@latest` |
| Upgrade the background service | `npx omgvela@latest upgrade` |
| Uninstall the background service | `npx omgvela@latest service uninstall` |

When you launch a newer version while an older background service is running, Vela offers to upgrade in place. By default it waits up to 10 minutes for active requests and WebSockets to finish so nothing is interrupted; if requests are still open when time runs out, the upgrade waits for the next restart.

## Dashboard & CLI commands

Inside the dashboard, click or press `1`–`6` to switch tabs, and press `?` to view keyboard and mouse shortcuts.

- `npx omgvela@latest setup` — run the setup wizard again (set `OMGVELA_NO_ONBOARDING=1` to skip it on first launch).
- `npx omgvela@latest doctor` — check local config, file permissions, connectivity to OhMyGPT, TLS, and background service health. Works even when Vela is stopped. Add `--json` for structured output (exits with code `1` if any check fails).
- `npx omgvela@latest probe` — test endpoint speeds on demand. Waits with live progress in a terminal, or triggers a background test when scripted/piped. Use `--wait` or `--async` to choose explicitly, `--endpoint <id>` to test one endpoint, and `--timeout 240` to set the wait limit in seconds (exit code `6` means the wait timed out while the test continues in the background).
- `npx omgvela@latest diagnostics -o report.zip` — export a privacy-checked diagnostics ZIP for troubleshooting (API keys, request bodies, headers, and local paths are automatically excluded).

### Language and terminal tips

- **Language:** change it in **Settings** (tab `4`), save it via `npx omgvela@latest config set language en_US`, or override it with `OMGVELA_LANG`. Supported values: `auto`, `en_US`, `zh_CN`, `zh_TW`, `ja_JP`, `ko_KR`, `ru_RU`.
- **Misaligned borders or icons:** set `OMGVELA_ASCII=1` to switch to plain ASCII symbols.
- **Selecting text:** hold `Shift` while dragging, or press `M` to toggle mouse capture (`OMGVELA_MOUSE=0` starts with mouse capture off).
- **Clipboard over SSH:** Vela uses terminal clipboard sequences (OSC 52) when copying; set `OMGVELA_OSC52=0` to disable them.

## Docker

Run Vela bound to localhost only, with a named volume for settings:

```sh
docker run --rm -v omgvela-data:/data -p 127.0.0.1:22333:22333 ghcr.io/dogenet-llc/omgvela
```

If you prefer a bind mount instead of a named volume, create a dedicated empty directory with the right ownership and permissions first:

```sh
mkdir -p ./vela-data
sudo chown 65532:65532 ./vela-data && sudo chmod 700 ./vela-data
docker run --rm -v "$PWD/vela-data:/data" -p 127.0.0.1:22333:22333 ghcr.io/dogenet-llc/omgvela
```

**Security note:** Enabling LAN access exposes plaintext HTTP traffic (including API keys) to your local network. Only enable it on a trusted network. The control API always stays local to this machine.

## Prebuilt binaries (GitHub Releases)

If you prefer not to use Node.js, download the x64 or arm64 archive for your OS from [GitHub Releases](https://github.com/DogeNet-LLC/omgvela/releases) and verify it against `SHA256SUMS`. On Windows, keep `omgvelad.exe` next to `omgvela.exe` for background service support.

Note that release binaries are currently unsigned. Windows may show a SmartScreen warning, and macOS may block browser downloads or display an unidentified developer notice when registering the background service. After verifying the checksum on macOS, clear the download quarantine flag with:

```sh
xattr -d com.apple.quarantine ./omgvela
```

## Build from source

Requires Go 1.27 or later:

```sh
go build -o omgvela ./cmd/omgvela
./omgvela
```

For headless environments or scripts, run `./omgvela run --no-tui` for plain logs or `./omgvela status --json` for a JSON status snapshot.

## License

[MIT](./LICENSE)
