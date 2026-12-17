# OhMyGPT Vela

*語言：[English](./README.md) · [简体中文](./README.zh-CN.md) · [繁體中文](./README.zh-TW.md) · [日本語](./README.ja.md) · [한국어](./README.ko.md) · [Русский](./README.ru.md)*

輕量級本機智慧代理，自動為你的每次 [OhMyGPT](https://www.ohmygpt.com) API 請求挑選目前網路下最快、最穩定的節點。

- **依請求大小智慧選路**：持續量測各節點的延遲、上傳速度與串流穩定度，短對話與大型檔案／長上下文上傳各自走最快的路線。
- **不重複送出，不重複計費**：請求送出前若遇節點異常會立即切換；一旦請求已經發出，絕不會改由其他節點重送，避免重複扣費或重複觸發工具呼叫。
- **純透傳、零侵入**：API 金鑰留在你的應用程式中，Vela 原樣轉送請求，不改動任何內容。
- **互動式終端面板**：即時查看請求耗時、節點測速與一鍵複製的接入設定，內建 6 種語言（`English`、`简体中文`、`繁體中文`、`日本語`、`한국어`、`Русский`）。

## 快速開始

支援 macOS、Linux 與 Windows，需安裝 Node.js 18 或以上版本：

```sh
npx omgvela@latest
```

首次啟動會進入簡短的設定精靈，依序選擇語言、執行方式（背景服務或僅在目前終端機執行）以及本機埠號（預設 `22333`）。除非你的 OhMyGPT 帳戶配置了專屬節點，否則可以直接略過 API 金鑰步驟。

如果 Vela 已在背景執行，再次執行 `npx omgvela@latest` 會直接開啟即時控制面板。

### 連接你的應用程式

將應用程式的 API Base URL 指向本機 Vela，API 金鑰照常填在應用程式中即可：

| 應用程式 / SDK | Base URL / 環境變數 |
| --- | --- |
| OpenAI SDK 及相容應用程式 | `OPENAI_BASE_URL=http://127.0.0.1:22333/v1` |
| Anthropic SDK / Claude Code | `ANTHROPIC_BASE_URL=http://127.0.0.1:22333` *（不帶 `/v1`）* |
| Google Gemini SDK | `GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:22333` |
| OpenAI Codex | `base_url = "http://127.0.0.1:22333/v1"` |

> 提示：在控制面板的 **概覽** 分頁中，按 `s` 可切換不同工具的貼上用設定片段（包含 Windows PowerShell 與 `~/.codex/config.toml`），按 `y` 一鍵複製。

## 作為背景服務執行

若想在關閉終端機後讓 Vela 持續於背景運作，可在前景面板按 `q` 並選擇 **安裝為背景服務**，或直接以命令列管理：

| 操作 | 指令 |
| --- | --- |
| 安裝並啟動背景服務 | `npx omgvela@latest service install` |
| 開啟控制面板 | `npx omgvela@latest` |
| 升級背景服務 | `npx omgvela@latest upgrade` |
| 解除安裝背景服務 | `npx omgvela@latest service uninstall` |

當背景已有舊版服務在執行，而你啟動了較新版本時，Vela 會提示是否就地升級。預設最多會等候 10 分鐘，讓進行中的請求與 WebSocket 連線自然結束後再重新啟動，不中斷作業；若逾時仍有未完成請求，更新會改在下次重新啟動時生效。

## 控制面板與常用指令

在控制面板中，點擊分頁或按 `1`–`6` 切換頁面，按 `?` 可查看全部鍵盤與滑鼠快捷操作。

- `npx omgvela@latest setup` — 重新執行設定精靈（設定 `OMGVELA_NO_ONBOARDING=1` 可在首次啟動時略過）。
- `npx omgvela@latest doctor` — 檢查本機組態、檔案權限、與 OhMyGPT 的連線、TLS 及背景服務健康狀態，即使 Vela 未執行也能檢查。加上 `--json` 可輸出結構化結果，有任何失敗項時結束碼為 `1`。
- `npx omgvela@latest probe` — 立即執行節點測速。在終端機中預設等候並顯示即時進度，在腳本或管線中預設改於背景觸發。可用 `--wait` 或 `--async` 明確指定行為，`--endpoint <id>` 單獨測試某個節點，`--timeout 240` 設定等候秒數（逾時回傳結束碼 `6`，測速會持續在背景進行）。
- `npx omgvela@latest diagnostics -o report.zip` — 匯出已通過隱私檢查的診斷 ZIP 檔以便排查問題（會自動排除 API 金鑰、請求本文、標頭與本機路徑）。

### 語言與終端機小技巧

- **切換語言**：可在 **設定** 分頁（標籤 `4`）直接切換，或執行 `npx omgvela@latest config set language zh_TW` 儲存，也可透過環境變數 `OMGVELA_LANG` 臨時覆蓋。支援：`auto`、`en_US`、`zh_CN`、`zh_TW`、`ja_JP`、`ko_KR`、`ru_RU`。
- **邊框對齊異常或圖示亂碼**：設定 `OMGVELA_ASCII=1` 改用純 ASCII 符號顯示。
- **選取複製文字**：按住 `Shift` 拖曳即可選取文字，或按 `M` 切換滑鼠擷取模式（設定 `OMGVELA_MOUSE=0` 可在啟動時預設關閉滑鼠擷取）。
- **SSH 剪貼簿**：Vela 複製文字時會使用終端機剪貼簿序列（OSC 52）；設定 `OMGVELA_OSC52=0` 可停用此行為。

## Docker 部署

以下命令僅將代理埠綁定在本機，並以命名卷保存設定：

```sh
docker run --rm -v omgvela-data:/data -p 127.0.0.1:22333:22333 ghcr.io/dogenet-llc/omgvela
```

若改用掛載主機目錄，請先建立專用空目錄並設定擁有者與權限：

```sh
mkdir -p ./vela-data
sudo chown 65532:65532 ./vela-data && sudo chmod 700 ./vela-data
docker run --rm -v "$PWD/vela-data:/data" -p 127.0.0.1:22333:22333 ghcr.io/dogenet-llc/omgvela
```

**安全提醒**：開啟區域網路存取後，代理會以明文 HTTP 接收同網段流量（包含 API 金鑰），請僅在可信任的網路中開啟。本機管理介面始終僅限本機存取。

## 獨立執行檔（GitHub Releases）

如果不想使用 Node.js，可從 [GitHub Releases](https://github.com/DogeNet-LLC/omgvela/releases) 下載對應作業系統的 x64 或 arm64 壓縮檔，並依 `SHA256SUMS` 驗證完整性。Windows 使用者若要啟用背景服務，請確保 `omgvelad.exe` 與 `omgvela.exe` 放在同一目錄中。

目前發布的執行檔尚未簽署。Windows 可能會跳出 SmartScreen 警告，macOS 也可能封鎖瀏覽器下載的檔案，或在註冊背景服務時提示未知開發者。在 macOS 上完成校驗確認安全後，可執行以下命令移除下載隔離屬性：

```sh
xattr -d com.apple.quarantine ./omgvela
```

## 從原始碼編譯

需要 Go 1.27 或以上版本：

```sh
go build -o omgvela ./cmd/omgvela
./omgvela
```

在無介面環境或腳本中，可執行 `./omgvela run --no-tui` 輸出純文字記錄，或執行 `./omgvela status --json` 取得 JSON 狀態快照。

## 授權條款

[MIT](./LICENSE)
