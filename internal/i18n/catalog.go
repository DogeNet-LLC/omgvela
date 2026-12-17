package i18n

// Catalog is every user-facing string of one locale. Call sites reference
// fields directly (cat.Overview.CardRouting), never string keys; the maps in
// Enum and Doctor are read through lookups that take a wire code.
//
// Conventions, all enforced by tests:
//   - Fields ending in F are fmt formats with explicit argument indexes
//     (%[1]s, %[2]d) so translations can reorder; every locale uses the same
//     verb multiset as en_US. No other field contains '%'.
//   - Doctor.Msg values use {name} placeholders filled by DoctorMessage.
//   - One field is one complete phrase; sentences are never concatenated.
//   - A max:"N" tag is a display-cell budget (CJK = 2) that holds in every
//     locale, for formats with worst-case arguments.
//
// The comment on each field is the en_US value and the translator contract.
type Catalog struct {
	Locale    Locale
	Endonym   string // the locale's own name for itself: "English"
	Common    Common
	Chrome    Chrome
	Tabs      [6]string `max:"14"` // "Overview" "Activity" "Endpoints" "Settings" "Service" "Diagnostics"
	Overview  Overview
	Activity  Activity
	Endpoints Endpoints
	Settings  Settings
	Service   Service
	Diag      Diag
	Doctor    Doctor
	Modal     Modal
	Keys      Keys
	Onboard   Onboard
	CLI       CLI
	Err       Err
	Enum      Enum
}

type Common struct {
	Yes, No, Cancel string `max:"14"` // "Yes" "No" "Cancel"
	On, Off         string `max:"4"`  // "ON" "OFF"
	Recommended     string `max:"14"` // "recommended"
	AgoF            string `max:"14"` // "%[1]s ago"
	Applied         string `max:"14"` // "Applied"
	Unsupported     string `max:"44"` // "Not available on this service version"
	Copied          string `max:"14"` // "Copied"
	CopiedOSC52     string `max:"40"` // "Sent to the terminal clipboard"
	CopyFailed      string `max:"48"` // "Copy failed — select the text manually"
	TooSmallF       string `max:"40"` // "Terminal too small — need %[1]d×%[2]d"
}

type Chrome struct {
	Connected, Waiting, Disconnected, Draining string `max:"20"` // "Connected" "Waiting for routes" "Disconnected" "Finishing requests"
	ModeService, ModeForeground                string `max:"12"` // "service" "foreground"
	AlertDisconnected                          string `max:"60"` // "Connection to Vela lost — reconnecting…"
	AlertUpdateRequired                        string `max:"60"` // "This version is no longer supported"
	AlertKeyRejected                           string `max:"60"` // "API key rejected — update it in Settings"
	AlertUpgradePending                        string `max:"60"` // "Upgrade pending — takes effect on the next restart"
	AlertLAN                                   string `max:"60"` // "LAN access is on — local traffic is unencrypted"
	AlertUpdate                                string `max:"60"` // "Update available"
	AlertNewerCLI                              string `max:"60"` // "This CLI is newer than the running service"
	AlertNotice                                string `max:"10"` // "Notice"
	AlertMoreF                                 string `max:"12"` // "+%[1]d more"
}

type Overview struct {
	CardConnection, CardRouting                           string `max:"16"` // "Connection" "Routing"
	HintBaseURL                                           string `max:"60"` // "Set your app's API base URL to this address"
	HintKey                                               string `max:"60"` // "Keep your API key in the app — Vela forwards it"
	KPIActive, KPIRequests, KPIBestRTT, KPITopUpload      string `max:"13"` // "Active" "Requests" "Best latency" "Top upload"
	KPIFailedF                                            string `max:"15"` // "failed: %[1]d"
	ColSize, ColPrimary, ColEstimate, ColSince, ColReason string `max:"8"`  // "SIZE" "PRIMARY" "EST" "SINCE" "REASON"
	NoRoute                                               string `max:"24"` // "no healthy endpoint"
	Provisional                                           string `max:"12"` // "estimating"
	FootKey, FootListening, FootConfig                    string `max:"10"` // "Key" "Listening" "Config"
	PrivateCountF                                         string `max:"14"` // "private: %[1]d"
}

type Activity struct {
	FilterAll, FilterErrors, FilterStream                      string `max:"8"`  // "All" "Errors" "Stream"
	Search                                                     string `max:"8"`  // "search"
	Live, Paused                                               string `max:"8"`  // "live" "paused"
	CountF                                                     string `max:"14"` // "%[1]d of %[2]d"
	ColStatus                                                  string `max:"3"`  // "ST"
	ColMethod, ColPath, ColEndpoint, ColTime, ColSize, ColHead string `max:"8"`  // "METHOD" "PATH" "ENDPOINT" "TIME" "SIZE" "TTFT"
	Empty, EmptyFiltered                                       string // "No requests yet — set your app's API URL to the address on Overview"  "Nothing matches this filter"
	RowConnect, RowUpload, RowGateway, RowTotal                string `max:"8"`  // "connect" "upload" "gateway" "total"
	NewConn, ReusedConn                                        string `max:"18"` // "new connection" "reused connection"
	HeadF                                                      string `max:"16"` // "TTFT %[1]s"
	Events, NoEvents                                           string // "Events" "No events yet"
}

type Endpoints struct {
	ColEndpoint, ColRTT, ColStall, ColFail, ColState string `max:"8"`  // "ENDPOINT" "LATENCY" "STALL" "FAIL" "STATE"
	ColPrimary                                       string `max:"5"`  // "PRIM"
	ColRegion, ColWeight, ColProbed, ColTrend        string `max:"8"`  // "REGION" "WEIGHT" "PROBED" "TREND"
	ProbingF                                         string `max:"36"` // "Probing — %[1]s %[2]d/%[3]d"
	Queued                                           string // "Probe queued…"
	Scheduled                                        string // "Probe scheduled"
	CooldownF                                        string // "Probe cooldown — retry in %[1]ds"
	Private, Public                                  string `max:"10"` // "private" "public"
	Weight, Probed, NotProbed                        string // "weight" "probed" "not probed yet"
	Trend                                            string `max:"8"` // "trend"
	TrendRangeF                                      string // "%[1]s–%[2]s · recent samples: %[3]d"
	Estimate                                         string `max:"10"` // "estimate"
	Formula                                          string `max:"60"` // "Latency + upload time + stall risk + failure penalty"
	RetryInF                                         string // "retry in %[1]s"
	SortF                                            string `max:"18"` // "sort: %[1]s"
	SortDefault                                      string `max:"8"`  // "default"
	Empty                                            string // "No endpoints yet — fetching server list…"
}

type Settings struct {
	GroupGeneral, GroupAccount, GroupNetwork            string `max:"18"` // "General" "Account" "Network"
	Language, Port, LAN, APIKey, Extra, Proxy, LogLevel string `max:"18"` // "Language" "Port" "LAN access" "API key" "Extra endpoints" "Upstream proxy" "Log level"
	LangAuto                                            string `max:"18"` // "Auto (system)"
	LangPreview                                         string `max:"30"` // "preview — Enter to save"
	LangLockedF                                         string `max:"30"` // "locked by %[1]s"
	PortListening, PortFree, PortInUse                  string `max:"14"` // "listening" "available" "in use"
	PortInvalid                                         string // "Enter a port between 1 and 65535"
	PortPrivileged                                      string // "Ports below 1024 may need elevated privileges"
	LANLoopback, LANOpen                                string `max:"24"` // "this device only" "open to your network"
	KeyUnset, KeySaved, KeyEnv                          string `max:"18"` // "not set" "saved" "from environment"
	KeyEnvLocked                                        string // "Set by the environment — change it there"
	KeyVerifying                                        string `max:"14"` // "verifying…"
	KeyAcceptedF                                        string `max:"26"` // "private endpoints: %[1]d"
	KeyRejected                                         string `max:"14"` // "rejected"
	KeyUnverified                                       string `max:"20"` // "not verified yet"
	KeyHint                                             string // "Optional — unlocks your private endpoints. Leave empty to clear."
	ExtraCountF, ExtraNone                              string `max:"16"` // "%[1]d configured" "none"
	ExtraHint                                           string // "https://host[:port], comma-separated, up to 32"
	ExtraInvalidF                                       string // "Not a valid HTTPS URL: %[1]s"
	ProxyDirect, ProxyEnv, ProxySet                     string `max:"18"` // "direct" "from environment" "configured"
	ProxyHint                                           string // "http://, socks5://, socks5h:// or env · empty = direct"
	ProxyInvalid                                        string // "Expected http, socks5, socks5h or env"
}

type Service struct {
	CardStatus, CardActions                               string `max:"14"` // "Service" "Actions"
	Running, Stopped, NotInstalled, Foreground, NoManager string `max:"26"` // "Running" "Stopped" "Not installed" "Foreground session" "No service manager here"
	Uptime, Path, AutoStart, Linger                       string `max:"12"` // "up" "Path" "Auto-start" "Linger"
	LingerOffF                                            string // "Service stops at logout — run: %[1]s"
	VersionCLI, VersionService                            string `max:"10"` // "CLI" "Service"
	UpgradeAvailable, UpToDate                            string `max:"20"` // "upgrade available" "up to date"
	Install, Start, Stop, Restart, Upgrade, Uninstall     string `max:"12"` // "Install" "Start" "Stop" "Restart" "Upgrade" "Uninstall"
	OffInstalled, OffNotInstalled, OffRunning, OffStopped string `max:"20"` // "already installed" "install first" "already running" "not running"
	ConfirmInstall                                        string // "Install and start the background service?"
	ConfirmUninstall                                      string // "Remove the background service? Your settings are kept."
	ConfirmStart                                          string // "Start the service?"
	ConfirmStop                                           string // "Stop the service? Connected apps will lose their connection."
	ConfirmRestart                                        string // "Restart now? Active requests will be interrupted."
	ConfirmUpgradeF                                       string // "Upgrade the service to %[1]s? It waits up to 10 minutes for active requests."
	ConfirmForceF                                         string // "Force restart now? Active requests: %[1]d"
	DoneF                                                 string // "%[1]s: done"
	DrainWaiting                                          string // "Waiting for requests to finish"
	DrainRestarting                                       string // "Restarting…"
	DrainCancelled                                        string // "Upgrade postponed — active requests did not finish in time"
	DrainStatsF                                           string `max:"36"` // "%[1]d active · %[2]d WS · %[3]s left"
	DrainOldestF                                          string // "oldest request %[1]s"
}

type Diag struct {
	HealthTitle            string `max:"18"` // "Health check"
	LastRunF               string `max:"24"` // "last run %[1]s ago"
	RunningChecks          string // "Running checks…"
	OfflineNote            string // "Service not running — local checks only"
	Fix                    string `max:"6"`  // "fix"
	MoreF                  string `max:"12"` // "%[1]d more"
	BundleTitle            string `max:"24"` // "Diagnostics bundle"
	Includes, Excludes     string `max:"10"` // "Includes" "Excludes"
	IncludesList           string // "version, settings without secrets, status, endpoints, recent requests and log, env variable names, health report"
	ExcludesList           string // "API keys, private hosts and paths, bodies, headers, queries, local file paths"
	Exporting              string // "Exporting…"
	Scrubbed               string `max:"18"` // "privacy checked"
	Blocked                string // "Export blocked — the bundle did not pass the privacy check"
	RecentErrors, NoErrors string // "Recent errors" "No recent errors"
}

// Doctor labels the doctor report. Each map is keyed by the wire value its
// lookup receives.
type Doctor struct {
	Group  map[string]string // check group: local, network, account, service
	Status map[string]string // status of one check: ok, warn, fail, skip; the CLI summary with counts is CLI.DoctorSummaryF
	Title  map[string]string `max:"20"` // check title by check id
	Msg    map[string]string // result message by code, with {name} placeholders filled by DoctorMessage
}

type Modal struct {
	QuitTitle                       string // "Stop Vela?"
	QuitBody                        string // "Vela is running in this terminal. Stopping it disconnects your apps."
	QuitStop, QuitInstall, QuitKeep string `max:"22"` // "Stop" "Install as service" "Keep running"
	LANTitle                        string // "Open to your local network?"
	LANBody                         string // "Other devices will be able to use this proxy.\nTraffic — including API keys — is plaintext HTTP.\nYour firewall may ask for permission."
	LANConfirm                      string `max:"18"` // "Open to LAN"
	ClearKeyTitle                   string // "Clear the saved API key?"
	ClearKeyBody                    string // "Private endpoints are removed until you add a key again."
	InputHint                       string `max:"36"` // "Enter save · Esc cancel"
	HelpTitle                       string // "Keyboard & mouse"
	MouseHint                       string // "Click tabs and rows · wheel scrolls"
	SelectHint                      string // "Shift+drag selects text"
}

type Keys struct { // footer and help-sheet labels
	SwitchTab, NextTab, Move, Change, Select, Toggle, Back, Help, Quit string `max:"16"`
	// "switch tab" "next" "move" "change" "select / open" "toggle" "back / close" "help" "quit"
	CopyURL, CopySnippet, NextSnippet string `max:"16"` // "copy URL" "copy snippet" "next snippet"
	Pause, Resume, Search, Filter     string `max:"16"` // "pause" "resume" "search" "filter"
	Details, ProbeOne, ProbeAll, Sort string `max:"16"` // "details" "probe" "probe all" "sort"
	Edit, Run                         string `max:"16"` // "edit" "run"
	Force, CancelUpgrade              string `max:"16"` // "force" "cancel"
	Rerun, Export, Scroll             string `max:"16"` // "re-run" "export" "scroll"
	Mouse                             string `max:"16"` // "mouse on/off"
}

type Onboard struct {
	Welcome                                                                         string // "Welcome to Vela"
	Tagline                                                                         string `max:"64"` // "Picks the fastest OhMyGPT endpoint for every request."
	StepF                                                                           string `max:"16"` // "Step %[1]d of %[2]d"
	LangPrompt                                                                      string // "Choose your language"
	LangAutoF                                                                       string // "Auto — detected %[1]s"
	ModePrompt                                                                      string // "How should Vela run?"
	ModeService, ModeForeground                                                     string `max:"30"` // "Background service" "This terminal only"
	ModeServiceDesc                                                                 string `max:"68"` // "Starts at login and keeps running after you close this terminal."
	ModeForegroundDesc                                                              string `max:"68"` // "Runs until you quit. You can install the service later."
	ModeUnavailableF                                                                string // "Background service is not available here (%[1]s)"
	WhyContainer, WhyNoSystemd, WhyRoot                                             string // "container" "no systemd" "running as root"
	ModeRunningService                                                              string // "Already running as a background service"
	ModeRunningForeground                                                           string // "Running in another terminal — quit it there to install the service"
	PortPrompt                                                                      string // "Local port"
	PortBusyF                                                                       string // "%[1]d is in use — suggesting %[2]d"
	KeyPrompt                                                                       string // "Private API key"
	KeyOptional                                                                     string `max:"40"` // "optional — press Enter to skip"
	KeyExplain                                                                      string // "Only used to discover your private endpoints.\nYour apps keep using their own key."
	KeyRejected                                                                     string // "Rejected — check the key, or clear the field to skip"
	KeyDeferred                                                                     string // "Could not verify right now — it will be checked after start"
	Installing, Starting                                                            string // "Installing the service…" "Starting…"
	InstallFailedF                                                                  string // "Could not install the service: %[1]s"
	UseForeground, Retry                                                            string `max:"30"` // "Continue in this terminal" "Retry"
	SaveFailedF                                                                     string // "Could not save your settings: %[1]s"
	StepConfig, StepProbe, StepRoute                                                string `max:"28"` // "Fetching configuration" "Measuring endpoints" "Choosing routes"
	Slow                                                                            string // "Still working — press Enter to continue and let it finish in the background"
	ReadyTitle                                                                      string // "Vela is ready"
	ReadyBody                                                                       string // "Point your apps at this address:"
	SkipConfirm                                                                     string // "Skip setup and use the defaults?"
	HintContinue, HintChoose, HintBack, HintSkip, HintQuit, HintNextField, HintOpen string `max:"24"`
	// "Enter continue" "↑↓ choose" "Esc back" "Esc skip setup" "Ctrl+C quit" "Tab next field" "Enter open dashboard"
}

type CLI struct {
	Tagline                                             string // "Picks the fastest OhMyGPT endpoint for every request"
	Usage, Flags                                        string // "Usage" "Flags"
	GroupRun, GroupInspect, GroupManage, GroupConfigure string // "Run" "Inspect" "Manage" "Configure"
	// one-line command summaries
	CmdRoot, CmdRun, CmdSetup, CmdStatus, CmdDoctor, CmdProbe, CmdDiagnostics, CmdVersion string `max:"48"`
	// "Open the dashboard or run Vela in this terminal" "Start in the foreground" "Run the guided setup again"
	// "Show connection status" "Check your setup and suggest fixes" "Measure endpoints now"
	// "Export a privacy-checked diagnostics ZIP" "Print the version"
	CmdService, CmdUpgrade, CmdConfig, CmdKey, CmdSelftest, CmdDaemon, CmdHelp string `max:"48"`
	// "Install, start, stop or remove the service" "Upgrade the running service to this version"
	// "Read or change settings" "Set, clear or inspect the private API key" "Verify this installation"
	// "Run under a service manager" "Show help"
	// flag descriptions
	FlagJSON, FlagQuiet, FlagNoTUI, FlagListen, FlagLogFormat, FlagSystem string `max:"48"`
	// "Output as JSON" "No output; exit code only" "Print plain logs instead of the dashboard"
	// "Listen on 127.0.0.1:port or 0.0.0.0:port" "text or json" "Manage the system-wide service (Linux, root)"
	FlagWait, FlagAsync, FlagEndpoint, FlagTimeout, FlagOutput, FlagForce, FlagWaitSeconds, FlagOnTimeout, FlagStdin, FlagPurge string `max:"48"`
	// "Wait until probing finishes (default in shell)" "Run in background (default in scripts)"
	// "Probe one endpoint by id" "Seconds to wait (default 240)" "Destination file" "Replace the same version"
	// "Seconds to wait for active requests" "cancel or force" "Read the key from standard input" "Also delete settings, key, cache and logs"
	HelpMore                                              string // "Run omgvela help <command> for details."
	UnknownCommandF                                       string // "Unknown command \"%[1]s\"."
	DidYouMeanF                                           string // "Did you mean \"%[1]s\"?"
	SeeHelp                                               string // "Run omgvela help for usage."
	UsageErrorF                                           string // "Invalid arguments. Run omgvela help %[1]s."
	AskStartService                                       string // "Start the installed service?"
	AskUpgrade                                            string // "Upgrade the running service?"
	PromptKey                                             string // "API key"
	IncompatibleF                                         string // "Service %[1]s needs a newer CLI. Run npx omgvela@latest"
	OlderService                                          string // "An older service is running. Run omgvela upgrade."
	NewerServiceF                                         string // "A newer service (%[1]s) is running."
	NotRunning                                            string // "Vela is not running. Start it with: omgvela"
	LblAddress, LblRequests, LblRoutes, LblKey, LblConfig string `max:"10"` // "Address" "Requests" "Routes" "Key" "Config"
	RequestsF                                             string // "%[1]d active · %[2]d WS · %[3]d total · %[4]s ok"
	ProbeFinishedF                                        string // "Probe finished in %[1]s"
	ProbeTimeoutF                                         string // "Still probing after %[1]ds. Check again with omgvela status."
	ProbeUnknownF                                         string // "No endpoint with id \"%[1]s\"."
	DoctorSummaryF                                        string // "Passed: %[1]d · warnings: %[2]d · failed: %[3]d"
	DoctorAllGood                                         string // "Everything looks good."
	SetupNeedsTTY                                         string // "setup needs an interactive terminal. Use omgvela config set and omgvela key set --stdin."
	DiagSavedF                                            string // "Saved %[1]s (%[2]s, privacy checked)"
}

type Err struct {
	Unavailable      string // "Cannot connect to the Vela service"
	Refused          string // "Change refused, or the port is unavailable"
	Cooldown         string // "Probe cooldown — try again shortly"
	Blocked          string // "Diagnostics export blocked by the privacy check"
	Control          string // "Could not reach the Vela service"
	Busy             string // "Another Vela instance is using this data directory"
	TerminalRequired string // "An interactive terminal is required"
	Settings         string // "settings.json is invalid"
	Permissions      string // "Unsafe storage permissions — need a 0700 directory and 0600 files"
	KeyFromEnv       string // "The API key is supplied by the environment"
}

// Enum labels wire codes. Each map is keyed by the code that the lookup
// method of the same name receives: c.Breaker("half-open") reads
// Breaker["half-open"]. Unknown codes pass through unchanged.
type Enum struct {
	Breaker      map[string]string `max:"8"`  // breaker state, in user words rather than breaker jargon
	Verification map[string]string `max:"12"` // API key verification
	Phase        map[string]string `max:"8"`  // probe phase
	SwitchReason map[string]string `max:"16"` // why a size bucket changed its primary endpoint
	RouteReason  map[string]string `max:"10"` // why a request used its endpoint
	EventKind    map[string]string `max:"8"`  // daemon event kind
	Bucket       map[string]string `max:"12"` // request size bucket
	Manager      map[string]string `max:"18"` // service manager
	RequestError map[string]string `max:"28"` // request errorCode
	Event        map[string]string // activity log entry by event code; {name} takes the event's param
}
