# OhMyGPT Vela

*언어: [English](./README.md) · [简体中文](./README.zh-CN.md) · [繁體中文](./README.zh-TW.md) · [日本語](./README.ja.md) · [한국어](./README.ko.md) · [Русский](./README.ru.md)*

현재 네트워크 환경에서 가장 빠르고 안정적인 서버로 [OhMyGPT](https://www.ohmygpt.com) API 요청을 자동 라우팅하는 가벼운 로컬 프록시입니다.

- **요청 크기별 스마트 라우팅** — 지연 시간, 업로드 속도, 스트리밍 안정성을 지속적으로 측정하여 짧은 채팅 요청과 대용량 컨텍스트 업로드 각각에 가장 빠른 경로를 선택합니다.
- **중복 요청·중복 과금 방지** — 요청을 보내기 전에 엔드포인트 장애가 발생하면 즉시 다른 서버로 전환합니다. 일단 요청 전송이 시작되면 다른 서버로 절대 재전송하지 않습니다.
- **투명한 패스스루** — API 키는 기존 앱에 그대로 두고, Vela는 요청 내용을 수정하지 않고 원형 그대로 전달합니다.
- **대화형 터미널 대시보드** — 실시간 요청 소요 시간, 엔드포인트 속도, 바로 복사해 쓰는 설정 스니펫을 제공하며 6개 언어를 내장했습니다(`English`, `简体中文`, `繁體中文`, `日本語`, `한국어`, `Русский`).

## 빠른 시작

Node.js 18 이상이 필요하며 macOS, Linux, Windows에서 동작합니다.

```sh
npx omgvela@latest
```

처음 실행하면 짧은 설정 마법사가 열려 언어, 실행 방식(백그라운드 서비스 또는 현재 터미널에서만 실행), 로컬 포트(기본값 `22333`)를 차례로 안내합니다. OhMyGPT 계정에 프라이빗 엔드포인트가 설정되어 있지 않다면 API 키 단계는 건너뛰어도 됩니다.

Vela가 이미 실행 중일 때 `npx omgvela@latest`를 실행하면 실시간 대시보드가 바로 열립니다.

### 앱 연결하기

앱의 API Base URL만 로컬 Vela 주소로 바꾸고, OhMyGPT API 키는 평소처럼 앱에 그대로 설정하면 됩니다.

| 앱 / SDK | Base URL / 환경 변수 |
| --- | --- |
| OpenAI SDK 및 호환 앱 | `OPENAI_BASE_URL=http://127.0.0.1:22333/v1` |
| Anthropic SDK / Claude Code | `ANTHROPIC_BASE_URL=http://127.0.0.1:22333` *(`/v1` 제외)* |
| Google Gemini SDK | `GOOGLE_GEMINI_BASE_URL=http://127.0.0.1:22333` |
| OpenAI Codex | `base_url = "http://127.0.0.1:22333/v1"` |

> 팁: 대시보드의 **개요** 탭에서 `s`를 눌러 도구별 설정 스니펫(PowerShell 및 `~/.codex/config.toml` 포함)을 전환하고, `y`를 눌러 바로 복사할 수 있습니다.

## 백그라운드 서비스로 실행

터미널을 닫은 뒤에도 Vela를 계속 실행하려면 포그라운드 세션에서 `q`를 눌러 **서비스로 설치**를 선택하거나, 명령줄에서 직접 관리하세요.

| 작업 | 명령 |
| --- | --- |
| 백그라운드 서비스 설치 및 시작 | `npx omgvela@latest service install` |
| 대시보드 열기 | `npx omgvela@latest` |
| 백그라운드 서비스 업그레이드 | `npx omgvela@latest upgrade` |
| 백그라운드 서비스 제거 | `npx omgvela@latest service uninstall` |

이전 버전의 백그라운드 서비스가 실행 중인 상태에서 새 버전을 실행하면 제자리 업그레이드 여부를 묻습니다. 기본적으로 진행 중인 요청과 WebSocket 연결이 자연스럽게 끝날 때까지 최대 10분간 기다린 뒤 재시작하므로 작업이 끊기지 않습니다. 제한 시간이 지나도 열려 있는 요청이 남아 있으면 다음 재시작 시 업그레이드가 적용됩니다.

## 대시보드 및 CLI 명령

대시보드 안에서는 탭을 클릭하거나 `1`–`6` 키로 화면을 전환하고, `?` 키로 키보드·마우스 단축키를 확인할 수 있습니다.

- `npx omgvela@latest setup` — 설정 마법사를 다시 실행합니다(첫 실행 시 마법사를 건너뛰려면 `OMGVELA_NO_ONBOARDING=1` 설정).
- `npx omgvela@latest doctor` — 로컬 설정, 파일 권한, OhMyGPT 연결 상태, TLS, 백그라운드 서비스 상태를 점검합니다. Vela가 중지된 상태에서도 실행할 수 있으며, `--json`으로 구조화된 출력을 받을 수 있습니다(실패 항목이 있으면 종료 코드 `1`).
- `npx omgvela@latest probe` — 엔드포인트 속도를 수동으로 즉시 측정합니다. 터미널에서는 실시간 진행률을 표시하며 완료를 기다리고, 스크립트나 파이프에서는 백그라운드로 실행합니다. `--wait` 또는 `--async`로 동작을 직접 지정할 수 있으며, `--endpoint <id>`로 단일 엔드포인트만 측정하고 `--timeout 240`으로 대기 시간(초)을 설정할 수 있습니다(대기 시간 초과 시 종료 코드 `6`을 반환하며 측정은 백그라운드에서 계속됩니다).
- `npx omgvela@latest diagnostics -o report.zip` — 문제 해결용으로 개인정보 검사를 거친 진단 ZIP 파일을 내보냅니다(API 키, 요청 본문, 헤더, 로컬 경로는 자동으로 제외됩니다).

### 언어 및 터미널 팁

- **언어 변경**: **설정** 탭(`4`)에서 바꾸거나 `npx omgvela@latest config set language ko_KR`로 저장할 수 있으며, `OMGVELA_LANG` 환경 변수로 일시적으로 덮어쓸 수 있습니다. 지원 값: `auto`, `en_US`, `zh_CN`, `zh_TW`, `ja_JP`, `ko_KR`, `ru_RU`.
- **테두리 어긋남 또는 아이콘 깨짐**: `OMGVELA_ASCII=1`을 설정하면 순수 ASCII 기호로 표시됩니다.
- **텍스트 선택**: `Shift` 키를 누른 채 드래그하거나 `M` 키로 마우스 캡처를 전환하세요(`OMGVELA_MOUSE=0`으로 시작 시 마우스 캡처를 끌 수 있습니다).
- **SSH 환경 클립보드**: 복사 시 터미널 클립보드 시퀀스(OSC 52)를 사용합니다. 비활성화하려면 `OMGVELA_OSC52=0`을 설정하세요.

## Docker

로컬호스트에만 포트를 바인딩하고 네임드 볼륨에 설정을 저장해 실행하는 방법입니다.

```sh
docker run --rm -v omgvela-data:/data -p 127.0.0.1:22333:22333 ghcr.io/dogenet-llc/omgvela
```

네임드 볼륨 대신 호스트 디렉터리를 바인드 마운트하려면 먼저 전용 빈 디렉터리를 만들고 소유권과 권한을 설정하세요.

```sh
mkdir -p ./vela-data
sudo chown 65532:65532 ./vela-data && sudo chmod 700 ./vela-data
docker run --rm -v "$PWD/vela-data:/data" -p 127.0.0.1:22333:22333 ghcr.io/dogenet-llc/omgvela
```

**보안 주의**: LAN 접근을 켜면 API 키를 포함한 트래픽이 로컬 네트워크에 평문 HTTP로 노출됩니다. 신뢰할 수 있는 네트워크에서만 활성화하세요. 제어 API는 항상 이 기기 내부로만 제한됩니다.

## 사전 빌드 바이너리 (GitHub Releases)

Node.js를 사용하지 않으려면 [GitHub Releases](https://github.com/DogeNet-LLC/omgvela/releases)에서 OS에 맞는 x64 또는 arm64 압축 파일을 내려받고 `SHA256SUMS`로 무결성을 검증하세요. Windows에서 백그라운드 서비스를 사용하려면 `omgvelad.exe`를 `omgvela.exe`와 같은 폴더에 두어야 합니다.

현재 배포되는 바이너리는 코드 서명이 되어 있지 않습니다. Windows에서는 SmartScreen 경고가 표시될 수 있고, macOS에서는 브라우저로 받은 파일 실행이나 백그라운드 서비스 등록 시 확인되지 않은 개발자 경고가 뜰 수 있습니다. macOS에서 체크섬을 검증한 뒤 아래 명령으로 격리 속성을 해제하세요.

```sh
xattr -d com.apple.quarantine ./omgvela
```

## 소스에서 빌드

Go 1.27 이상이 필요합니다.

```sh
go build -o omgvela ./cmd/omgvela
./omgvela
```

헤드리스 환경이나 스크립트에서는 `./omgvela run --no-tui`로 일반 텍스트 로그를 출력하거나 `./omgvela status --json`으로 JSON 상태 스냅샷을 조회할 수 있습니다.

## 라이선스

[MIT](./LICENSE)
