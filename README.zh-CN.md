# OhMyGPT Vela

*语言：[English](./README.md) · [简体中文](./README.zh-CN.md) · [繁體中文](./README.zh-TW.md) · [日本語](./README.ja.md) · [한국어](./README.ko.md) · [Русский](./README.ru.md)*

轻量级本地智能代理，自动为你的每次 [OhMyGPT](https://www.ohmygpt.com) API 请求选择当前网络下最快、最稳定的节点。

- **按请求大小智能选路**：持续监测各节点的延迟、上传速度与流式稳定性，小文本对话与大文件/长上下文上传各自走最快的线路。
- **不重复发包，不重复扣费**：请求发送前遇到节点异常会立即切换；一旦请求已经发出，绝不会换节点重发，避免重复计费或重复触发工具调用。
- **纯透传，零侵入**：API 密钥仍保留在你的客户端中，Vela 原样转发请求，不修改请求内容。
- **交互式终端面板**：实时查看请求耗时、节点测速与一键接入配置，内置 6 种语言（`English`、`简体中文`、`繁體中文`、`日本語`、`한국어`、`Русский`）。

## 快速开始

支持 macOS、Linux 和 Windows，需先安装 Node.js 18 或更高版本：

```sh
npx omgvela@latest
```

首次启动会进入简短的引导向导，依次选择语言、运行方式（后台服务或仅当前终端）以及本地端口（默认 `22333`）。除非你的账号配置了专属私有节点，否则可以直接跳过 API 密钥一步。

如果 Vela 已在后台运行，再次执行 `npx omgvela@latest` 会直接打开控制面板。

### 接入你的客户端

把客户端的 API 地址（Base URL）指向本地 Vela，API 密钥照常填在客户端中即可：

| 客户端 / SDK | Base URL / 环境变量 |
| --- | --- |
| OpenAI SDK 及兼容客户端 | `OPENAI_BASE_URL=http://127.0.0.1:22333/v1` |
| Anthropic SDK / Claude Code | `ANTHROPIC_BASE_URL=http://127.0.0.1:22333` *（不带 `/v1`）* |
| Google Gemini SDK | `GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:22333` |
| OpenAI Codex | `base_url = "http://127.0.0.1:22333/v1"` |

> 提示：在控制面板的 **概览** 页中，按 `s` 可切换不同工具的接入代码（含 Windows PowerShell 和 `~/.codex/config.toml` 配置），按 `y` 一键复制。

## 作为后台服务运行

如果想在关闭终端后让 Vela 继续在后台工作，可在前台面板按 `q` 并选择 **安装为后台服务**，或者直接用命令行管理：

| 操作 | 命令 |
| --- | --- |
| 安装并启动后台服务 | `npx omgvela@latest service install` |
| 打开控制面板 | `npx omgvela@latest` |
| 升级后台服务 | `npx omgvela@latest upgrade` |
| 卸载后台服务 | `npx omgvela@latest service uninstall` |

使用新版本命令打开面板时，Vela 会提示是否就地升级旧版后台服务。升级默认最多等待 10 分钟，等正在进行的请求和 WebSocket 连接自然完成后再重启，避免打断业务；若超时仍有未完成请求，更新会在下次重启时生效。

## 控制面板与常用命令

在控制面板中，点击标签或按 `1`–`6` 切换页面，按 `?` 查看全部快捷键和鼠标操作。

- `npx omgvela@latest setup` — 重新运行引导向导（设置 `OMGVELA_NO_ONBOARDING=1` 可跳过首次启动向导）。
- `npx omgvela@latest doctor` — 检查本地配置、文件权限、到 OhMyGPT 的网络连通性、TLS 以及后台服务状态，Vela 未启动时也能运行。加 `--json` 输出结构化结果，存在失败项时退出码为 `1`。
- `npx omgvela@latest probe` — 立即对节点测速。在终端中默认等待并显示进度，用于脚本或管道时默认在后台触发。可通过 `--wait` / `--async` 手动指定行为，`--endpoint <id>` 测单个节点，`--timeout 240` 设置等待秒数（等待超时返回退出码 `6`，测速会在后台继续）。
- `npx omgvela@latest diagnostics -o report.zip` — 导出通过隐私检查的诊断压缩包用于排查问题（自动剔除 API 密钥、请求正文、请求头与本机路径）。

### 语言与终端小贴士

- **切换语言**：可在 **设置** 页（标签 `4`）直接预览切换，或执行 `npx omgvela@latest config set language zh_CN` 保存，也可用环境变量 `OMGVELA_LANG` 临时覆盖。支持：`auto`、`en_US`、`zh_CN`、`zh_TW`、`ja_JP`、`ko_KR`、`ru_RU`。
- **终端边框错位或图标乱码**：设置 `OMGVELA_ASCII=1` 切换为纯 ASCII 字符显示。
- **鼠标划选复制文字**：按住 `Shift` 拖动即可选中文本，或按 `M` 切换鼠标模式（启动时传 `OMGVELA_MOUSE=0` 可默认关闭鼠标捕获）。
- **SSH 剪贴板**：Vela 复制文本时会通过终端剪贴板序列（OSC 52）写入本机剪贴板；设置 `OMGVELA_OSC52=0` 可关闭该行为。

## Docker 部署

以下命令仅向本机开放代理端口，并使用命名卷持久化配置：

```sh
docker run --rm -v omgvela-data:/data -p 127.0.0.1:22333:22333 ghcr.io/dogenet-llc/omgvela
```

如需挂载宿主机目录，请先新建专用空目录并设置权限：

```sh
mkdir -p ./vela-data
sudo chown 65532:65532 ./vela-data && sudo chmod 700 ./vela-data
docker run --rm -v "$PWD/vela-data:/data" -p 127.0.0.1:22333:22333 ghcr.io/dogenet-llc/omgvela
```

**安全提示**：开启局域网访问后，代理将以明文 HTTP 接收同网段请求（包含 API 密钥），请仅在可信网络中开启。本地管理接口始终仅限本机访问。

## 独立二进制（GitHub Releases）

如果不想安装 Node.js，可从 [GitHub Releases](https://github.com/DogeNet-LLC/omgvela/releases) 下载对应系统的 x64 / arm64 压缩包，并对照 `SHA256SUMS` 校验文件完整性。Windows 用户如需安装后台服务，请确保 `omgvelad.exe` 与 `omgvela.exe` 位于同一目录。

目前发布的二进制文件暂未签名。Windows 可能弹出 SmartScreen 提示，macOS 可能拦截浏览器下载的程序，或在注册后台服务时提示开发者身份未知。在 macOS 上核对校验和确认文件可信后，可执行以下命令解除下载隔离：

```sh
xattr -d com.apple.quarantine ./omgvela
```

## 从源码编译

需要 Go 1.27 或更高版本：

```sh
go build -o omgvela ./cmd/omgvela
./omgvela
```

在无界面环境或脚本中，可用 `./omgvela run --no-tui` 输出纯文本日志，或用 `./omgvela status --json` 获取 JSON 状态快照。

## 许可证

[MIT](./LICENSE)
