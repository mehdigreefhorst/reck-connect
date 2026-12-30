package main

import (
	"context"
	"flag"
	"fmt"
	"log/slog"
	"net"
	nethttp "net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
	"github.com/rudie-verweij/reck-connect/daemon/internal/artifacts"
	"github.com/rudie-verweij/reck-connect/daemon/internal/channel"
	"github.com/rudie-verweij/reck-connect/daemon/internal/chats"
	"github.com/rudie-verweij/reck-connect/daemon/internal/codexhooks"
	"github.com/rudie-verweij/reck-connect/daemon/internal/config"
	"github.com/rudie-verweij/reck-connect/daemon/internal/db"
	"github.com/rudie-verweij/reck-connect/daemon/internal/delivery"
	"github.com/rudie-verweij/reck-connect/daemon/internal/events"
	"github.com/rudie-verweij/reck-connect/daemon/internal/hooks"
	httpsrv "github.com/rudie-verweij/reck-connect/daemon/internal/http"
	"github.com/rudie-verweij/reck-connect/daemon/internal/inbox"
	"github.com/rudie-verweij/reck-connect/daemon/internal/journal"
	"github.com/rudie-verweij/reck-connect/daemon/internal/launcher"
	"github.com/rudie-verweij/reck-connect/daemon/internal/mountprobe"
	"github.com/rudie-verweij/reck-connect/daemon/internal/orchestrator"
	"github.com/rudie-verweij/reck-connect/daemon/internal/pty"
	"github.com/rudie-verweij/reck-connect/daemon/internal/sessions"
	"github.com/rudie-verweij/reck-connect/daemon/internal/stoplight"
	"github.com/rudie-verweij/reck-connect/daemon/internal/summaries"
	"github.com/rudie-verweij/reck-connect/daemon/internal/usage"
	"github.com/rudie-verweij/reck-connect/daemon/internal/ws"
	"github.com/rudie-verweij/reck-connect/proto"
)

const Version = "0.1.0"

func main() {
	var (
		configPath     = flag.String("config", defaultConfigPath(), "path to projects.toml")
		addr           = flag.String("addr", ":7315", "listen address")
		claudeBin      = flag.String("claude", "claude", "command to spawn for claude panes")
		tokenFile      = flag.String("token-file", "", "explicit path to a 0600 bearer token file; empty = walk default chain ($RECK_TOKEN_FILE → ~/.config/reck/token → /etc/reck-stationd/token)")
		installHooks   = flag.Bool("install-hooks", false, "install Claude Code hooks and exit")
		uninstallHooks = flag.Bool("uninstall-hooks", false, "remove Claude Code hooks and exit")
		noInstallHooks = flag.Bool("no-install-hooks", false, "skip auto-installing Claude Code hooks at startup")

		installCodexHooks    = flag.Bool("install-codex-hooks", false, "install Codex CLI hooks (~/.codex/config.toml) and exit")
		uninstallCodexHooks  = flag.Bool("uninstall-codex-hooks", false, "remove Codex CLI hooks and exit")
		noInstallCodexHooks  = flag.Bool("no-install-codex-hooks", false, "skip auto-installing Codex CLI hooks at startup")
		modeFlag             = flag.String("mode", string(agent.ModeStation), "host posture: station (default; daemon runs on the always-on station Mac) or local (daemon runs on the user's laptop alongside Satellite)")
		launcherPath         = flag.String("pane-launcher", defaultPaneLauncherPath(), "absolute path to the reck-pane-launcher helper binary; empty disables the helper and reverts to in-process pane spawn (issue #225)")
		paneHolderMode       = flag.String("pane-holder", defaultPaneHolderMode, "auto|on|off: run each new chat under its own reck-pane-holder, so it (and the jobs it started) survives a daemon restart and is reattached at boot. auto (the default) is on for --mode=station on Linux and off everywhere else; on is refused on macOS. Without the flag, $RECK_PANE_HOLDER is used. Turned off, the next boot stops the holders an earlier run left and resumes their chats normally; if enabling fails, running holders are still taken back")
		paneHolderUnitPrefix = flag.String("pane-holder-unit-prefix", pty.DefaultHolderUnitPrefix, "name prefix of the systemd scopes pane holders run in (<prefix><pane id>.scope); tests use their own")
		paneHolderSlice      = flag.String("pane-holder-slice", pty.DefaultHolderSlice, "systemd slice new pane-holder scopes start in, so each chat's memory is read from its scope (empty: the user manager's default slice); tests use their own")
		paneHolderBin        = flag.String("pane-holder-bin", defaultPaneHolderPath(), "absolute path to the reck-pane-holder binary, used while pane holders are on")
		holderUpgradeMinute  = flag.Duration("holder-upgrade-minute", pty.HolderUpgradeCheckInterval, "for tests: how long one minute of the holder-upgrade setting is (idle time, gap; the check runs once per such minute); 0 turns the upgrade check off")

		quotaPollInterval = flag.Duration("usage-poll-interval", usage.DefaultQuotaPollInterval,
			"how often to poll account-level 5h/7d quota, independent of pane activity; 0 disables polling")
	)
	// The orchestrator's pre-edit hook runs this same binary; it must
	// start fast and touch nothing else, so it is handled before flags.
	if len(os.Args) == 3 && os.Args[1] == orchestrator.HookSubcommand {
		orchestrator.RunPreEditHook(os.Stdin, os.Stdout, os.Args[2], time.Now())
		return
	}
	// The station uninstall stops every pane holder through its socket.
	if len(os.Args) >= 2 && os.Args[1] == stopPaneHoldersSubcommand {
		os.Exit(runStopPaneHolders(os.Args[2:], os.Stdout))
	}
	// The Reck channel (a plugin's MCP server inside each Claude chat)
	// speaks MCP on stdio, so nothing else may write to stdout.
	if len(os.Args) == 2 && os.Args[1] == "channel" {
		if err := channel.Run(context.Background(), os.Stdin, os.Stdout, channel.EnvFromOS()); err != nil {
			fmt.Fprintln(os.Stderr, "reck channel:", err)
			os.Exit(1)
		}
		return
	}
	flag.Parse()

	// Logs go to stderr: systemd sends it to the journal on Linux, and the
	// macOS LaunchAgent appends it to ~/Library/Logs/reck-stationd.log
	// (stdout goes to the same file there).
	logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	// Validate --mode early so a typo never reaches Manager construction
	// (where it would silently fall through to the station-mode preamble
	// — exactly the skew window Phase 6 atomicity is meant to prevent).
	mode, err := parseDaemonMode(*modeFlag)
	if err != nil {
		// fmt.Fprintf to stderr + exit 2 mirrors the convention `flag`
		// itself uses for unknown flags, so shell wrappers / launchd
		// already treat 2 as "argv problem; don't auto-restart".
		fmt.Fprintf(os.Stderr, "reck-stationd: %v\n", err)
		os.Exit(2)
	}
	logger.Info("daemon mode", "mode", string(mode))

	// Wire RECK_STATION_ROOT into config.ManagedProjectsRoot.
	//
	// Station mode: the env var is REQUIRED. Fail-fast keeps the
	// satellite/daemon contract symmetric — if the satellite is built
	// or installed with a non-default RECK_STATION_ROOT but the station
	// daemon ran without it, projects created via the "new" add-project
	// flow land at the package default and vanish from the rail (the
	// satellite translates them against the env-var path). Surfacing
	// the missing var here, before Manager construction, makes the
	// misconfiguration debuggable. Exit 2 matches the --mode validator
	// above; launchd's KeepAlive + ThrottleInterval=30 still respawns
	// but the operator sees repeated startup failures in the log
	// instead of a daemon "running" against the wrong path.
	//
	// Local mode: the env var is OPTIONAL. The local daemon is spawned
	// as a child of Satellite (`satellite/main/daemon-spawn.ts`),
	// inheriting `process.env`. After a fresh login (before the user
	// re-runs install-satellite.sh) `launchctl setenv RECK_STATION_ROOT`
	// has evaporated and the env var is unset. Fail-fast here would
	// regress every Satellite launch in that window. We keep the
	// historical package default in that case — local mode's project
	// root has different semantics anyway (it's a laptop-side default
	// for projects without an explicit cwd, not the station's mount
	// source-of-truth).
	if v := os.Getenv("RECK_STATION_ROOT"); v != "" {
		config.ManagedProjectsRoot = v
	} else if mode == agent.ModeStation {
		fmt.Fprintln(os.Stderr, "reck-stationd: RECK_STATION_ROOT must be set in --mode=station.")
		fmt.Fprintln(os.Stderr, "  Recovery (one of):")
		fmt.Fprintln(os.Stderr, "    1. Re-run install-station.sh (renders the plist with the env var):")
		fmt.Fprintln(os.Stderr, "         RECK_STATION_USER=<user> RECK_STATION_ROOT=<absolute-path> ./ops/install-station.sh")
		fmt.Fprintln(os.Stderr, "    2. Patch the existing plist in place:")
		fmt.Fprintln(os.Stderr, "         plutil -insert EnvironmentVariables.RECK_STATION_ROOT \\")
		fmt.Fprintln(os.Stderr, "           -string <absolute-path> ~/Library/LaunchAgents/eu.verwey.reck-stationd.plist")
		fmt.Fprintln(os.Stderr, "         launchctl kickstart -k gui/$(id -u)/eu.verwey.reck-stationd")
		os.Exit(2)
	}

	// Resolve the bearer token. The router reads it via
	// os.Getenv("DAEMON_TOKEN"), so we publish the resolved value into
	// the env after loading — single source of truth without
	// threading the token through every auth call site.
	//
	// Phase 1: prefer ~/.config/reck/token (LaunchAgent
	// path), fall through to /etc/reck-stationd/token (legacy
	// LaunchDaemon path) for in-flight migration. Explicit
	// --token-file=<path> bypasses the chain.
	//
	// Why this lives in main (not config.Load): projects registry
	// and bearer have orthogonal lifecycles; rotating the token
	// (edit file, kickstart service) shouldn't require a registry
	// round-trip.
	{
		var (
			tok, src string
			err      error
		)
		if *tokenFile != "" {
			// Explicit flag is the operator's most explicit intent —
			// it beats both the env var and the default chain.
			tok, src, err = config.ResolveToken(*tokenFile)
			if err != nil {
				logger.Error("token load failed", "err", err, "path", *tokenFile)
				os.Exit(1)
			}
		} else if config.PreferEnvToken(string(mode), os.Getenv("DAEMON_TOKEN")) {
			// Local mode under a supervising Satellite: the per-spawn
			// env token is authoritative (a stale ~/.config/reck/token
			// winning the chain 401'd every renderer request).
			// DAEMON_TOKEN is already in the env; nothing to publish.
			logger.Info("daemon token loaded", "source", "env:DAEMON_TOKEN (supervising Satellite)")
		} else {
			cands := config.DefaultTokenCandidates()
			tok, src, err = config.ResolveTokenChain(cands)
			if err != nil {
				logger.Error("token load failed", "err", err, "candidates", cands)
				os.Exit(1)
			}
		}
		if tok != "" {
			os.Setenv("DAEMON_TOKEN", tok)
			logger.Info("daemon token loaded", "source", src)
		}
	}

	// One-shot management commands: install or uninstall hooks, then exit.
	// These run BEFORE the DAEMON_TOKEN fail-closed check below so an
	// operator can install hooks on a fresh box that hasn't had its
	// token file written yet.
	// The Claude trio and the Codex trio are independent: passing
	// --install-hooks --install-codex-hooks together installs both. Asking
	// to install and uninstall the SAME agent is a usage error, since
	// that's almost certainly a typo and the outcome would depend on
	// evaluation order.
	if *installHooks || *uninstallHooks || *installCodexHooks || *uninstallCodexHooks {
		home, err := os.UserHomeDir()
		if err != nil {
			logger.Error("cannot resolve $HOME", "err", err)
			os.Exit(1)
		}
		if (*installHooks && *uninstallHooks) || (*installCodexHooks && *uninstallCodexHooks) {
			logger.Error("install and uninstall for the same agent are mutually exclusive")
			os.Exit(1)
		}
		if *uninstallHooks {
			if err := hooks.Uninstall(home); err != nil {
				logger.Error("uninstall hooks failed", "err", err)
				os.Exit(1)
			}
			logger.Info("hooks uninstalled", "home", home)
		} else if *installHooks {
			if err := hooks.EnsureInstalled(home); err != nil {
				logger.Error("install hooks failed", "err", err)
				os.Exit(1)
			}
			logger.Info("hooks installed", "home", home)
		}
		if *uninstallCodexHooks {
			if err := codexhooks.Uninstall(home); err != nil {
				logger.Error("uninstall codex hooks failed", "err", err)
				os.Exit(1)
			}
			logger.Info("codex hooks uninstalled", "home", home)
		} else if *installCodexHooks {
			if err := codexhooks.EnsureInstalled(home); err != nil {
				logger.Error("install codex hooks failed", "err", err)
				os.Exit(1)
			}
			logger.Info("codex hooks installed", "home", home)
		}
		return
	}

	// Audit fix F3 : fail closed at startup if no DAEMON_TOKEN
	// was resolved (neither token-file nor env var). Combined with the
	// router-wide CORS allow-* and the previous "warn and disable
	// auth" behaviour, an unconfigured daemon could be driven from any
	// webpage in the user's browser. Refuse to come up at all so the
	// operator notices immediately rather than running a silently open
	// daemon. The router's authMiddleware also fail-closes for
	// belt-and-braces against any future code path that bypasses this
	// check. Placed AFTER the one-shot --install-hooks / --uninstall-hooks
	// branch so those management commands still work on a fresh box
	// before the token file has been written.
	if os.Getenv("DAEMON_TOKEN") == "" {
		logger.Error("DAEMON_TOKEN not configured; refusing to start. Set the env var or place a 0600 token file at one of the candidate paths.",
			"token_file_flag", *tokenFile,
			"default_candidates", config.DefaultTokenCandidates())
		os.Exit(1)
	}

	// an earlier release binary resolution: resolve every agent / shell binary to
	// an absolute path once, at startup, so pane-spawn argv never
	// depends on $PATH at exec time. This closes the PATH-shadow
	// attack class where a writable earlier-PATH directory could
	// swap in a malicious `claude` / `codex` / shell binary.
	//
	// Startup-time resolution is a one-shot using the daemon's OWN
	// $PATH (set by the launchd plist / operator's shell), which is
	// trusted — a pane child later getting a poisoned PATH via any
	// means still cannot influence what the daemon execs.
	//
	// ORDERING (an earlier release review fix #3): the default shell MUST be
	// resolved BEFORE config.Load. Otherwise Load would see a bare
	// $SHELL (e.g. "zsh" on hosts where /etc/passwd stores the bare
	// name) and drop any persisted project that omits its `shell`
	// field as "bare binary name rejected". That would silently lose
	// user projects across a daemon restart. Resolve here, install
	// into config via SetDefaultShell, then Load — persisted projects
	// inherit the resolved absolute path.
	//
	// Policy:
	//   - --claude: must resolve. Fatal on failure — the daemon has
	//     no useful function without it.
	//   - default $SHELL: must resolve. Fatal on failure — the
	//     fallback for any project that registers without its own
	//     Shell field.
	//   - codex: best-effort. Not every station ships codex; when
	//     it's missing we log a warning and pass nil through to the
	//     adapter, which returns ErrCodexNotAvailable at spawn time
	//     instead of fork/exec'ing a bare name.
	//
	// Persisted projects.toml paths go through the stricter
	// config.ResolveBinary (rejects bare names) — see config.Load.
	resolvedClaude, err := exec.LookPath(*claudeBin)
	if err != nil {
		logger.Error("resolve claude binary failed", "err", err, "candidate", *claudeBin)
		os.Exit(1)
	}
	if !filepath.IsAbs(resolvedClaude) {
		if abs, absErr := filepath.Abs(resolvedClaude); absErr == nil {
			resolvedClaude = abs
		}
	}
	logger.Info("claude binary resolved", "path", resolvedClaude)

	defaultShellCandidate := os.Getenv("SHELL")
	if defaultShellCandidate == "" {
		defaultShellCandidate = "/bin/zsh"
	}
	resolvedShell, err := exec.LookPath(defaultShellCandidate)
	if err != nil {
		logger.Error("resolve default shell failed", "err", err, "candidate", defaultShellCandidate)
		os.Exit(1)
	}
	if !filepath.IsAbs(resolvedShell) {
		if abs, absErr := filepath.Abs(resolvedShell); absErr == nil {
			resolvedShell = abs
		}
	}
	logger.Info("default shell resolved", "path", resolvedShell)
	defaultShellArgv := []string{resolvedShell, "-l"}
	// Publish the resolved default into config so Load() uses it for
	// projects that omit their `shell` field. MUST precede Load.
	config.SetDefaultShell(defaultShellArgv)

	var codexCmd []string
	if rc, err := exec.LookPath("codex"); err == nil {
		if !filepath.IsAbs(rc) {
			if abs, absErr := filepath.Abs(rc); absErr == nil {
				rc = abs
			}
		}
		codexCmd = []string{rc}
		logger.Info("codex binary resolved", "path", rc)
	} else {
		logger.Warn("codex unavailable on this station; codex panes will return an error at spawn", "err", err)
	}

	// reck-pane-launcher (issue #225). The helper exists solely to be the
	// TCC responsible-process for pane children — reck-stationd spawns it
	// once at startup with responsibility_spawnattrs_setdisclaim, and
	// every subsequent pane spawn fork+exec runs inside the helper. This
	// means macOS attributes Accessibility / AppleEvents API calls from
	// claude / MCP servers / sub-shells back to the helper binary path,
	// not to reck-stationd. The helper is restartable without killing
	// panes (its children get reparented to launchd and keep running) and
	// the AX grant on the helper survives daemon restarts.
	//
	// An empty --pane-launcher flag falls through to the legacy in-process
	// spawn path so dev rebuilds without `make install` still work.
	var paneLauncher *launcher.Launcher
	if *launcherPath != "" {
		if !filepath.IsAbs(*launcherPath) {
			if abs, absErr := filepath.Abs(*launcherPath); absErr == nil {
				*launcherPath = abs
			}
		}
		l, err := launcher.New(*launcherPath)
		if err != nil {
			logger.Warn("pane-launcher unavailable; falling back to in-process spawn (panes will need AX grant on reck-stationd, see issue #225)", "err", err, "path", *launcherPath)
		} else if err := l.Start(); err != nil {
			logger.Warn("pane-launcher failed to start; falling back to in-process spawn", "err", err, "path", *launcherPath)
		} else {
			paneLauncher = l
			pty.SetPaneLauncher(l)
			logger.Info("pane-launcher ready", "path", *launcherPath, "pid", l.HelperPID(), "sock", l.SocketPath())
		}
	} else {
		logger.Info("pane-launcher disabled by flag; using in-process spawn")
	}

	// --pane-holder (docs/plans/chats-survive-daemon-restart.md). auto, the
	// default, is on for a Linux station and off elsewhere; "on" is refused
	// on macOS. Any failure to enable (no holder binary, ...) keeps today's
	// daemon-held ptys rather than stopping the daemon, and is logged as an
	// error. On Linux each holder starts through the pane launcher inside
	// its own systemd user scope.
	holderFlagSet := false
	flag.Visit(func(f *flag.Flag) { holderFlagSet = holderFlagSet || f.Name == "pane-holder" })
	holderSetting, envErr := paneHolderSetting(holderFlagSet, *paneHolderMode, os.Getenv(paneHolderEnv))
	if envErr != nil {
		logger.Error("pane-holder: bad env value", "err", envErr)
	}
	holderMode := resolvePaneHolderMode(holderSetting, runtime.GOOS, mode)
	holders, err := configurePaneHolders(holderMode, *paneHolderBin, *paneHolderUnitPrefix, *paneHolderSlice)
	if err != nil {
		fmt.Fprintf(os.Stderr, "reck-stationd: %v\n", err)
		os.Exit(2)
	}
	switch {
	case holders.startsNew:
		logger.Info("pane-holder on: new chats start under reck-pane-holder", "bin", *paneHolderBin, "setting", holderSetting)
	case holders.reattach:
		logger.Error("pane-holder DEGRADED: holders could not be enabled; chats still running in holders are taken back, but new chats use daemon-held ptys and end on every daemon restart. Fix the cause and restart",
			"err", holders.degraded, "bin", *paneHolderBin, "setting", holderSetting)
	case holders.degraded != "":
		logger.Error("pane-holder not enabled; chats use daemon-held ptys and end on every daemon restart",
			"err", holders.degraded, "bin", *paneHolderBin, "setting", holderSetting)
	default:
		logger.Info("pane-holder off: chats use daemon-held ptys", "setting", holderSetting)
	}
	paneHoldersOn := holders.reattach

	// The machine id names this daemon in chat ids, and is the key of its
	// rows in reck.db, so it is known before storage opens.
	machine, err := orchestrator.MachineID(mode == agent.ModeStation, os.Getenv(orchestrator.StationNameEnv), filepath.Dir(*configPath))
	if err != nil && mode == agent.ModeStation {
		// Never fall back: chats would be stored under the wrong machine.
		fmt.Fprintf(os.Stderr, "reck-stationd: %v\n", err)
		os.Exit(2)
	}
	if err != nil {
		logger.Warn("machine id unavailable; using a fixed name", "err", err)
		machine = "local:00000000"
	}
	// Projects and the session index: projects.toml and JSON files on the
	// Mac, reck.db on the station (imported from the files once).
	st := openStorage(logger, mode == agent.ModeStation, machine, *configPath, sessions.DefaultDir())
	var chatJournal *journal.Journal // the station's; closed before reck.db
	reg, warns, err := st.Projects.Load()
	if err != nil {
		logger.Error("config load failed", "err", err, "path", *configPath)
		os.Exit(1)
	}
	for _, w := range warns {
		logger.Warn("config warning", "err", w.Error())
	}
	logger.Info("loaded config", "projects", len(reg.Projects), "path", *configPath)

	// Auto-install Claude Code lifecycle hooks on every startup. Idempotent
	// via the reck-hook-v1 marker — repeated daemon restarts do no new work
	// once hooks are in place, but a fresh station or a wiped settings.json
	// self-heals without manual intervention. Failures degrade gracefully:
	// the stoplight just falls back to the byte-flow heuristic for panes
	// where hook events never arrive.
	if !*noInstallHooks {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if err := hooks.EnsureInstalled(home); err != nil {
				logger.Warn("auto-install hooks failed; continuing without them", "err", err)
			} else {
				logger.Info("Reck Claude Code hooks ready", "settings", filepath.Join(home, ".claude", "settings.json"))
			}
		}
	}

	// Same posture for Codex CLI hooks: idempotent EnsureInstalled on every
	// startup, gated behind --no-install-codex-hooks. Failures are
	// non-fatal — codex panes then spawn without stoplight signal and
	// degrade to the byte-flow heuristic, exactly as they behaved before
	// the hooks existed.
	if !*noInstallCodexHooks {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if err := codexhooks.EnsureInstalled(home); err != nil {
				logger.Warn("auto-install codex hooks failed; continuing without them", "err", err)
			} else {
				logger.Info("Reck Codex CLI hooks ready", "config", filepath.Join(home, ".codex", "config.toml"))
			}
		}
	}

	// Session index: lets us surface a "Resume…" picker after a pane
	// exits / daemon restarts. nil when unavailable — claude panes then run
	// exactly as before, without resume.
	sessStore := st.Sessions

	// Token/quota telemetry store. Best-effort like the session index —
	// if the DB can't open we run exactly as before, just without usage
	// tracking. Closed on shutdown below.
	var usageStore *usage.Store
	var usageIngester *usage.Ingester
	var usageBackfiller *usage.Backfiller
	var usageQuotaPoller *usage.QuotaPoller
	var usagePlanProbe *usage.PlanProbe
	// The user's saved poll choice, or the flag for a station that has
	// never had one. Resolved once here and handed to the runner below.
	pollSettings := usage.PollSettings{Enabled: true, Interval: *quotaPollInterval}
	if usageDir := usage.DefaultDir(); usageDir != "" {
		if store, err := openUsage(logger, st, machine, usageDir); err != nil {
			logger.Warn("usage telemetry unavailable", "err", err, "dir", usageDir)
		} else {
			usageStore = store
			usageIngester = usage.NewIngester(store)
			usageBackfiller = usage.NewBackfiller(store, "")
			usageQuotaPoller = usage.NewQuotaPoller(store)
			usagePlanProbe = usage.NewPlanProbe(store)
			pollSettings = usage.LoadPollSettings(store, *quotaPollInterval)
			logger.Info("usage telemetry ready", "dir", usageDir,
				"quota_poll", pollSettings.Effective())
		}
	}

	// Claude chats start with the Reck channel once its plugin is
	// installed (ops/install-station-linux.sh), so inbox notices arrive as
	// channel events rather than typed text.
	claudeCmd := []string{resolvedClaude}
	homeDir, _ := os.UserHomeDir()
	channelsOn := homeDir != "" && channel.PluginInstalled(homeDir)
	if channelsOn {
		claudeCmd = append(claudeCmd, channel.ChannelsFlag...)
		logger.Info("claude chats start with the reck channel", "plugin", channel.PluginID)
	}
	mgr := pty.NewManagerFromConfig(pty.ManagerConfig{
		Projects:     reg.Projects,
		ClaudeCmd:    claudeCmd,
		CodexCmd:     codexCmd,
		DefaultShell: defaultShellArgv,
		ConfigPath:   *configPath,
		ProjectStore: st.Projects,
		// On a degraded project list, "unknown project" may only mean the
		// copy is old: leave such held chats running.
		KeepUnclaimedHolders: st.Degraded,
		Sessions:             sessStore,
		Mode:                 mode,
		HibernateAfter:       pty.DefaultHibernateAfter,
		// The on/off choice lives beside projects.toml; absent means off.
		HibernateSettingsPath: filepath.Join(filepath.Dir(*configPath), "hibernation.json"),
		// Each pane's recent output, replayed when its chat is resumed in
		// a new pane (phase 7).
		ScrollbackDir: scrollbackDir(),
	})
	wsH := &ws.Handler{Manager: mgr, Logger: logger}
	srv := &httpsrv.Server{
		Manager:        mgr,
		WS:             wsH,
		StartedAt:      time.Now(),
		Version:        Version,
		CodexAvailable: len(codexCmd) > 0,
		Usage:          usageIngester,
		UsageStore:     usageStore,
		// So PUT /usage/poll-settings reaches the running poller and a new
		// interval takes effect without a restart.
		UsageQuotaPoller: usageQuotaPoller,
	}
	// Hook events a holder chat fired while no daemon was up are applied
	// through the live endpoints' code when the chat is taken back (phase
	// 5); installed before the boot scan below.
	mgr.SetSpoolReplayer(srv.ReplaySpool)
	// And while serving: a live event from a holder pane drains its spool.
	srv.SpoolDrain = mgr.DrainSpoolAfterLiveEvent

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Track every ctx-bound background goroutine so shutdown can
	// wait for them to exit before HTTP/WS teardown + pane kills
	// begin. Codex round-5 finding 10: `cancel()` alone isn't
	// enough — Go's select may legally service a ready ticker
	// before noticing `ctx.Done()`, so a last probe/stoplight tick
	// could still walk `AllPanes()` and race pane deletion. The
	// WaitGroup closes that race by blocking teardown until every
	// runner has returned.
	var bgWg sync.WaitGroup
	startBackground := func(fn func(ctx context.Context)) {
		bgWg.Add(1)
		go func() {
			defer bgWg.Done()
			fn(ctx)
		}()
	}
	startBackground(func(ctx context.Context) { stoplight.NewRunner(mgr).Run(ctx) })
	// Refresh was_live entries every 15s so the restore-on-reconnect
	// prompt has an accurate "running X seconds ago" label when the
	// daemon subsequently crashes.
	startBackground(func(ctx context.Context) { mgr.RunLivenessTicker(ctx, 15*time.Second) })
	startBackground(func(ctx context.Context) { mgr.RunHibernator(ctx, pty.HibernateCheckInterval) })
	// Flush any usage samples the change-gate withheld under the per-session
	// rate cap. Writes nothing for idle sessions — no heartbeat rows.
	startBackground(func(ctx context.Context) { usage.RunSampler(ctx, usageIngester, time.Minute) })
	// Poll account-level 5h/7d quota on a timer. The statusline path only
	// reports quota as a side effect of a Claude API response, so without
	// this the series goes blind whenever panes are idle, quota is spent
	// elsewhere, or a window resets. Unlike the sampler this DOES write
	// unconditionally, so a gap means the poller was down.
	//
	// The period is the user's saved choice (PUT /usage/poll-settings), and
	// the runner re-reads it while running, so this starting value is only
	// what it does until someone says otherwise.
	startBackground(func(ctx context.Context) {
		usage.RunQuotaPoller(ctx, usageQuotaPoller, pollSettings.Effective())
	})
	// Record the account's subscription tier (change-only), so quota
	// percentages can be read against the plan they are a percentage of.
	startBackground(func(ctx context.Context) {
		usage.RunPlanProbe(ctx, usagePlanProbe, usage.DefaultPlanProbeInterval)
	})
	// Backfill authoritative per-turn token counts from each live Claude
	// session's JSONL transcript (deduped by message_id). Claude panes are
	// exactly the panes carrying a SessionID.
	startBackground(func(ctx context.Context) {
		usage.RunBackfiller(ctx, usageBackfiller, func() []usage.SessionRef {
			var refs []usage.SessionRef
			for _, p := range mgr.AllPanes() {
				if p.SessionID == "" {
					continue
				}
				refs = append(refs, usage.SessionRef{
					SessionID: p.SessionID,
					Cwd:       p.Cwd,
					ProjectID: p.ProjectID,
					Agent:     "claude-code",
				})
			}
			return refs
		}, time.Minute)
	})

	// Phase 10a (an earlier release, plan rev 3.1): the phase-10 mount-loss
	// characterization confirmed a local pane whose cwd vanishes
	// (sshfs dropped, station folder removed, tailnet gone) keeps
	// its process alive with no visible signal. The mountprobe
	// watcher fills that gap by flipping the pane's effective
	// stoplight to red via SetCwdAvailable when os.Stat of its cwd
	// starts failing, and resetting on recovery. Only runs in
	// local mode — station panes live in native-filesystem cwds
	// where a probe would be noise, not signal.
	if mode == agent.ModeLocal {
		startBackground(func(ctx context.Context) {
			mountprobe.New(mgr, mountprobe.DefaultInterval, logger).Run(ctx)
		})
	}

	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		logger.Error("listen failed", "err", err, "addr", *addr)
		os.Exit(1)
	}
	logger.Info("listening", "addr", ln.Addr().String(), "version", Version)

	// phase 2: the daemon pidfile  is no
	// longer written. It existed solely so the reck-clipboard
	// sidecar could verify inbound UDS connections via
	// LOCAL_PEEREPID — with the sidecar retired, the file has no
	// readers.

	// Publish the daemon URL so panes we spawn — and the agent hook shims
	// running in those children — can POST lifecycle events back to us.
	// Bound to the actual listening address so it works even when --addr=:0.
	daemonURL := daemonURLFromAddr(ln.Addr().String())
	os.Setenv("RECK_DAEMON_URL", daemonURL)

	// Chats and the orchestrator. The machine id names this daemon in chat
	// ids; the orchestrator controller exists on every daemon. Its Run
	// keeps the orchestrator running once a satellite has opened it here.
	srv.Machine = machine
	srv.Inbox = openInbox(logger, st, mgr, machine)
	if srv.Inbox != nil {
		srv.InboxHub = startDelivery(srv.Inbox, mgr, machine, channelsOn)
	}
	// The strip's store comes from storage (files on the Mac, reck.db on
	// the station). Without a state directory (no HOME) the strip is off,
	// rather than writing next to wherever the daemon was started.
	if st.Artifacts != nil {
		srv.Artifacts = st.Artifacts
		srv.ArtifactSettings = artifacts.NewSettingsStoreOn(settingsBlob(logger, st.DB, machine, "artifacts-settings",
			filepath.Join(filepath.Dir(sessions.DefaultDir()), "artifacts-settings.json")))
	}
	srv.Reports = chats.NewReportLog()
	if st.DB != nil {
		chats.StoreReports(srv.Reports, st.DB, machine)
	}
	reports := srv.Reports
	sched, summarySettings := newSummaryScheduler(logger, mgr, machine, st.DB, func(r proto.ChatReport) { reports.Add(r) })
	sched.Lifetime = ctx
	srv.Summaries = sched
	srv.SummarySettings = summarySettings
	var journalHook func(*pty.Pane, events.Event)
	if st.DB != nil {
		// Every prompt, reply and turn, in reck.db (the station only).
		chatJournal = journal.New(st.DB)
		journalHook = chats.NewJournalHook(chatJournal, machine)
	}
	mgr.OnPaneEvent(chats.BothPaneEvents(chats.NewEventReporter(mgr, sched, machine), journalHook))
	startBackground(func(ctx context.Context) { runSummaryScheduler(ctx, sched) })
	if root, rerr := orchestratorRoot(mode); rerr != nil {
		logger.Warn("orchestrator unavailable", "err", rerr)
	} else if ctl, cerr := orchestrator.New(orchestrator.Config{Manager: mgr, Root: root, DaemonURL: daemonURL, Machine: machine, DB: st.DB, Summaries: sched,
		ReportInbox: reportInbox(srv.Inbox), Inbox: srv.Inbox}); cerr != nil {
		logger.Warn("orchestrator unavailable", "err", cerr)
	} else {
		srv.Orchestrator = ctl
		srv.Reports.Subscribe(ctl.Report)
		srv.TellOrchestrator = ctl.Request
		// Phase 10: an orchestrator's chat stays on its holder build while
		// it has work in flight.
		mgr.SetHolderUpgradeGuard(ctl.HolderUpgradeBusy)
		// Before ctl.Run's first autostart: an orchestrator whose holder
		// survived the restart is taken back, not started a second time.
		// (Run also calls it first; the scan runs once.)
		bootPaneHolders(mgr, holders, *paneHolderUnitPrefix)
		startBackground(ctl.Run)
	}

	// Auto-restore orphaned panes from the previous daemon run (issue
	// #228). Walks the sessions store for entries the prior daemon
	// last observed alive but that aren't bound to any pane in this
	// fresh process, and respawns each via the existing resume/restore
	// path. Drops the satellite-side "Restore?" prompt — by the time
	// the HTTP server starts serving, /restore-candidates returns empty.
	//
	// Ordering matters: this MUST run after RECK_DAEMON_URL is set
	// in the daemon's env, because Spawn forwards that var into the
	// child (paneBaseEnv allowlist) and the lifecycle-hook shim in
	// reck-claude-hook.sh exits silently when it's missing — meaning
	// auto-restored panes would have no stoplight signal otherwise.
	// Still runs before HTTP serve, so /restore-candidates is empty
	// from the satellite's perspective.
	//
	// CreatePaneWith is goroutine-safe; the call is fast (no per-pane
	// wait beyond the spawn syscall).
	//
	// First, with --pane-holder=on, take back the chats that kept running
	// in their pane holders through the restart (phase 4 of
	// docs/plans/chats-survive-daemon-restart.md): same pane ids, no
	// resume. Their session rows point at those live panes, so
	// RestoreOrphans below skips them. After orchestrator.New, so the
	// orchestrator's hidden project is known and its tokens resolve (and
	// already done above, before the orchestrator's first round, when it
	// started; the scan runs once). With the switch off, holders an
	// earlier run left are stopped instead, so their chats are resumed
	// once, here.
	bootPaneHolders(mgr, holders, *paneHolderUnitPrefix)
	if r := mgr.RestoreOrphans(0, 0); r.Restored+r.Dormant+r.Failed+r.ReadOnly > 0 {
		logger.Info("restore-orphans complete",
			"restored", r.Restored,
			"failed", r.Failed,
			"skipped", r.Skipped,
			"read_only", r.ReadOnly,
			"dormant", r.Dormant,
			"slept_for_memory", r.MemorySlept,
		)
	}
	// Saved output of chats long gone (after the restore took over what
	// it resumed).
	mgr.SweepScrollback()
	// Logs of holder chats that ended on their own (no close removes them).
	mgr.SweepHolderLogs()
	// Phase 10 of docs/plans/chats-survive-daemon-restart.md: move idle
	// chats off old holder builds (sleep, then wake on the current build).
	// Inert on macOS and with holders off or degraded; the setting is
	// GET/PUT /settings/holder-upgrade. After the boot scan and the
	// orchestrator's guard are in place.
	mgr.LoadHolderUpgradeSettings(filepath.Join(filepath.Dir(*configPath), "holder-upgrade.json"))
	mgr.SetHolderUpgradeMinute(*holderUpgradeMinute)
	startBackground(func(ctx context.Context) { mgr.RunHolderUpgrader(ctx, *holderUpgradeMinute) })

	// HTTP server hardening: timeouts + header cap. Justification for
	// each value lives on httpsrv.ApplyTimeouts so it's documented once
	// next to the defaults the test suite exercises.
	httpServer := &nethttp.Server{
		Handler: srv.Router(),
	}
	httpsrv.ApplyTimeouts(httpServer)

	// Sweep image-paste upload tmpdirs left over from a previous daemon
	// run (phase 1). Every `$TMPDIR/reck-pane-*` not belonging to a pane
	// registered now is orphaned and safe to remove; a chat reattached
	// from its pane holder keeps its pane id, and with it its uploads.
	// Best-effort; failures are logged.
	livePaneIDs := map[string]bool{}
	for _, p := range mgr.AllPanes() {
		livePaneIDs[p.ID] = true
	}
	httpsrv.SweepStalePaneUploadDirs(livePaneIDs)

	// phase 2: the reck-clipboard sidecar has been retired.
	// The daemon writes images to NSPasteboard directly via cgo
	// (internal/macclipboard) and spawns claude panes through the
	// direct PTY path. No probe, no dispatch switch, no env-signal
	// gate — the LaunchAgent install is the only supported deployment.
	go func() {
		if err := httpServer.Serve(ln); err != nil && err != nethttp.ErrServerClosed {
			logger.Error("http serve", "err", err)
		}
	}()
	if paneHoldersOn {
		// Hooks that fired while this daemon was booting (after the boot
		// scan replayed each chat's spool, before it served) were spooled
		// too: drain once more after the hooks' POST timeout has passed,
		// then periodically (a POST that timed out while serving), so the
		// lines are deduplicated inside the live nonce window.
		startBackground(func(ctx context.Context) {
			wait := spoolLateDrainDelay
			for {
				select {
				case <-time.After(wait):
					if n := mgr.DrainHolderSpools(); n > 0 {
						logger.Info("pane holder: spool drain", "applied", n)
					}
					wait = spoolDrainInterval
				case <-ctx.Done():
					return
				}
			}
		})
	}

	// Capture start time for uptime-on-shutdown attribution. Using ln's
	// bind time (rather than process start) keeps the number meaningful
	// even if startup itself stalls — "how long were we actually
	// serving" is what helps diagnose repeat-kill cycles.
	startedAt := time.Now()

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	received := <-sig
	// Best-effort attribution for the shutdown: log the signal name, our
	// parent pid + comm, and how long we ran. On a healthy LaunchDaemon
	// the parent is always launchd (pid 1), so this is a noisy-but-
	// cheap breadcrumb — when a rogue `launchctl kickstart -k` or
	// manual `kill` is responsible for repeat bounces, the log line
	// still shows the signal name and the uptime, which is usually
	// enough to reconstruct the blast radius from a single grep.
	//
	// macOS has no portable "who sent this signal" API (Darwin's
	// `si_pid` plumbing isn't reliable across LaunchDaemon / kernel
	// paths), so we don't try. Ppid is a reference point, not a
	// culprit.
	ppid := os.Getppid()
	logger.Info("shutting down",
		"signal", received.String(),
		"ppid", ppid,
		"ppid_comm", resolveProcComm(ppid),
		"uptime_s", int(time.Since(startedAt).Seconds()),
	)
	// Stop every background goroutine we started against `ctx`
	// (stoplight runner, liveness ticker, mountprobe in local
	// mode) BEFORE the rest of shutdown runs. Cancel + wait:
	// `cancel()` signals the runners; `bgWg.Wait()` blocks until
	// every runner's `for select` observes the cancellation and
	// returns. Without the Wait, Go's select could service a
	// ready ticker in-flight (codex round-5 finding 10) and
	// produce a last probe/stoplight tick that walks `AllPanes()`
	// during the HTTP + WS + pane-kill teardown below — which
	// would race pane deletion and emit bogus recovery log lines
	// as children die and files disappear.
	//
	// The Wait is BOUNDED. Codex round-6 finding 12 pointed out
	// that mountprobe's `os.Stat` can block indefinitely on the
	// exact failure this feature targets (a dead sshfs mount), so
	// an unbounded Wait would turn shutdown into a hang. If the
	// bounded wait times out we proceed with HTTP/WS/pane teardown
	// anyway; the stuck goroutine will die when the process exits.
	// 2 s matches shutdownCtx's budget and is long enough for a
	// normal tick to drain but short enough to stay inside launchd's
	// SIGKILL timeout.
	cancel()
	const bgWaitBudget = 2 * time.Second
	bgDone := make(chan struct{})
	go func() { bgWg.Wait(); close(bgDone) }()
	select {
	case <-bgDone:
		// all background runners returned
	case <-time.After(bgWaitBudget):
		logger.Warn("shutdown: background goroutines did not exit within budget; proceeding",
			"budget", bgWaitBudget.String())
	}
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	// Stop accepting new HTTP and WS upgrades first. Existing HTTP
	// handlers get to finish; existing WS sessions keep running —
	// httpServer.Shutdown only waits for non-hijacked handlers to
	// return, and nhooyr.Accept hijacks the conn out of the server's
	// tracking immediately.
	_ = httpServer.Shutdown(shutdownCtx)
	// Now coordinate with live per-pane WebSocket sessions: broadcast
	// a StatusGoingAway close frame so every client sees a clean
	// "daemon is shutting down" event instead of a bare TCP reset when
	// we subsequently kill panes. Bounded by ws.ShutdownCloseWait so a
	// stuck client can't delay pane teardown past launchd's kill
	// timeout.
	closeCtx, closeCancel := context.WithTimeout(context.Background(), ws.ShutdownCloseWait)
	wsH.Shutdown(closeCtx)
	closeCancel()
	// Close the telemetry DB only after the background sampler has stopped
	// AND the HTTP/WS servers are drained, so no in-flight usage-sample
	// write or /usage read can hit a closed *sql.DB.
	if usageStore != nil {
		_ = usageStore.Close()
	}
	// Kill every pane, except that a chat in a pane holder is detached
	// instead: it keeps running, with the jobs it started, for the next
	// daemon to reattach (--pane-holder=on only).
	mgr.ShutdownPanes()
	// Stop the reck-pane-launcher helper after panes are killed so any
	// final ExitNotice / fd close races resolve cleanly. Helper exit also
	// removes its socket file; nothing else needs to happen here. Order
	// matters: stopping the helper before pane kills would race the
	// per-pane control conn close against the helper's listener teardown.
	if paneLauncher != nil {
		paneLauncher.Stop()
		logger.Info("pane-launcher stopped")
	}
	// Last: shutting panes down still records their sessions.
	if chatJournal != nil {
		chatJournal.Close() // writes what is queued
	}
	if st.DB != nil {
		_ = st.DB.Close()
	}
	logger.Info("bye")
}

func defaultConfigPath() string {
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "reck", "projects.toml")
}

// defaultPaneLauncherPath returns the canonical install path for the
// reck-pane-launcher helper binary. install-station.sh installs it to
// /usr/local/bin/reck-pane-launcher; if that's missing (dev rebuild without
// `make install`), we fall back to a sibling binary next to reck-stationd
// itself so `go run ./daemon/cmd/reck-stationd` from a freshly-built tree
// still resolves a usable helper.
func defaultPaneLauncherPath() string {
	const installed = "/usr/local/bin/reck-pane-launcher"
	if _, err := os.Stat(installed); err == nil {
		return installed
	}
	if exe, err := os.Executable(); err == nil {
		sibling := filepath.Join(filepath.Dir(exe), "reck-pane-launcher")
		if _, err := os.Stat(sibling); err == nil {
			return sibling
		}
	}
	return installed // surface the canonical path even if missing — the launcher.New stat will produce a clear error
}

// parseDaemonMode normalises the --mode flag string to a typed
// agent.DaemonMode. Anything outside the closed set
// {"station","local"} is rejected with a clear error so a typo (e.g.
// "stations") fails fast at startup instead of silently falling
// through to the station preamble — the failure mode the Phase 6
// atomic-commit guidance is designed to avoid. Empty string is
// rejected too; the flag has a default of "station", so reaching this
// helper with "" means a caller deliberately overrode the default to
// the empty string and that's a misconfiguration, not a "use default".
func parseDaemonMode(s string) (agent.DaemonMode, error) {
	switch s {
	case string(agent.ModeStation):
		return agent.ModeStation, nil
	case string(agent.ModeLocal):
		return agent.ModeLocal, nil
	default:
		return "", fmt.Errorf("invalid --mode %q: must be %q or %q", s, agent.ModeStation, agent.ModeLocal)
	}
}

// daemonURLFromAddr converts a net.Listener Addr string (e.g. "[::]:7315",
// "0.0.0.0:7315", "127.0.0.1:7315", or a Tailscale/VPN IP like
// "100.64.0.1:7315") into an http:// URL the hook shims can reach.
//
// Hosts are mapped per-case:
//   - empty / "0.0.0.0" / "::" / "[::]" (wildcard listeners) → "127.0.0.1"
//     (loopback always works when the daemon binds to all interfaces).
//   - any other explicit host (e.g. a Tailscale IP a station is bound to)
//     → preserved as-is, because loopback would NOT be listening in that
//     case and the hook shim's curl would get connection-refused. A Linux
//     station bound to its Tailscale interface would otherwise silently
//     drop every agent-event POST, leaving the stoplight stuck on gray.
//
// orchestratorRoot is the directory the orchestrator's folder lives in:
// the managed projects root on a station (so the user reaches it from the
// Mac through the existing mount), a private directory on a local daemon.
func orchestratorRoot(mode agent.DaemonMode) (string, error) {
	if mode == agent.ModeStation {
		if config.ManagedProjectsRoot == "" {
			return "", fmt.Errorf("no managed projects root")
		}
		return config.ManagedProjectsRoot, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "reck", "orchestrator-root"), nil
}

func daemonURLFromAddr(a string) string {
	host, port, err := net.SplitHostPort(a)
	if err != nil {
		return "http://127.0.0.1" + a
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// resolveProcComm returns the `comm` (command name) for the given pid via
// `/bin/ps`, or "" on failure / invalid pid. Bounded by a 500 ms context
// timeout so a stuck fork can't stall the shutdown log line — the whole
// shutdown sequence is time-boxed (httpServer.Shutdown has a 5 s budget,
// launchd SIGKILLs at 20 s) and a blocking ps would eat into that.
// Used for SIGTERM attribution in the shutdown log; see the call site
// for why we don't try harder than this on macOS.
func resolveProcComm(pid int) string {
	if pid <= 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/bin/ps", "-o", "comm=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// summaryTick is how often the summaries scheduler checks for chats to
// summarise and orchestrator turns to report.
const summaryTick = 15 * time.Second

// newSummaryScheduler builds the chat summaries scheduler: its store
// under ~/.config/reck/summaries, forks started through the pane
// launcher, and the sweep of forks a previous run left behind.
func newSummaryScheduler(logger *slog.Logger, mgr *pty.Manager, machine string, d *db.DB, report func(proto.ChatReport)) (*summaries.Scheduler, *summaries.SettingsStore) {
	stateDir := filepath.Dir(sessions.DefaultDir())
	projectsDir, err := sessions.DefaultClaudeProjectsDir()
	if err != nil {
		logger.Warn("summaries: claude projects dir unknown", "err", err)
	}
	historyPath := ""
	if projectsDir != "" {
		historyPath = filepath.Join(filepath.Dir(projectsDir), "history.jsonl")
	}
	stateFile := filepath.Join(stateDir, "summary-forks.json")
	if err := summaries.Sweep(stateFile, projectsDir, historyPath); err != nil {
		logger.Warn("summaries: sweeping leftover forks failed", "err", err)
	}
	forker := &summaries.Forker{
		StateFile: stateFile,
		Timeout:   summaries.DefaultForkTimeout,
		Spawn: func(argv []string, cwd string, env []string) (summaries.Proc, error) {
			return pty.SpawnDetached(argv, cwd, env, 120, 40)
		},
	}
	// The limits are edited in the app's Orchestrator settings and read
	// on every tick.
	settings := summaries.NewSettingsStoreOn(settingsBlob(logger, d, machine, "summaries-settings", filepath.Join(stateDir, "summaries-settings.json")))
	return &summaries.Scheduler{
		Panes:       func() []summaries.PaneView { return chats.SummaryViews(mgr, machine) },
		ResumeArgv:  chats.ResumeArgvFor(mgr),
		Closed:      chats.ClosedSummaryView(mgr, machine),
		Store:       summaryStore(d, machine, stateDir),
		Forker:      forker,
		Report:      func(r proto.ChatReport) { report(r) },
		Settings:    settings.Get,
		ProjectsDir: projectsDir,
		HistoryPath: historyPath,
	}, settings
}

// runSummaryScheduler ticks the scheduler until ctx ends, then waits for
// running forks (cancelled with ctx) to clean up.
func runSummaryScheduler(ctx context.Context, sched *summaries.Scheduler) {
	t := time.NewTicker(summaryTick)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			sched.Wait()
			return
		case <-t.C:
			sched.Tick(ctx)
		}
	}
}

// openInbox opens the inbox store beside the session index and keeps each
// chat's subscriptions and permission under its chat id when the chat moves
// to a new session. Best-effort: without it POST /inbox answers 503 and
// everything else runs as before.
func openInbox(logger *slog.Logger, st storage, mgr *pty.Manager, machine string) *inbox.Store {
	store := inboxStore(logger, st, sessions.DefaultDir(), machine)
	if store == nil {
		return nil
	}
	mgr.OnSessionSwitch(func(projectID, from, to string) {
		oldID := chats.MakeID(machine, projectID, "", from)
		newID := chats.MakeID(machine, projectID, "", to)
		if err := store.MoveChat(oldID, newID); err != nil {
			logger.Warn("inbox: move chat on session switch", "err", err, "project", projectID)
		}
	})
	logger.Info("inbox ready", "reck_db", st.DB != nil)
	return store
}

// startDelivery tells each chat about its inbox messages, and returns the
// hub its Reck channel polls. Chats left with unread messages by the last
// run are told again.
func startDelivery(store *inbox.Store, mgr *pty.Manager, machine string, channelsOn bool) *delivery.Hub {
	hub := delivery.NewHub(time.Now)
	d := delivery.New(delivery.Config{
		Store:   store,
		Chats:   delivery.Panes{M: mgr, Lister: chats.NewManagerLister(mgr, machine), Channels: channelsOn},
		Channel: hub,
	})
	store.OnPosted(d.Tell)
	d.Tell(store.ChatsWithPending())
	return hub
}

// reportInbox posts a chat's report into its orchestrator's personal
// inbox. Nil without a store: reports are then typed in as before.
func reportInbox(store *inbox.Store) func(string, proto.ChatReport) error {
	if store == nil {
		return nil
	}
	return func(orchChatID string, rep proto.ChatReport) error {
		title := rep.Outcome
		if rep.Summary != "" {
			// A request's title is its first line; its body has the rest.
			first, _, _ := strings.Cut(rep.Summary, "\n")
			title += ": " + first
		}
		// An unreadable turn_at is left out: it only helps the app show the turn.
		turnAt, _ := time.Parse(time.RFC3339, rep.TurnAt)
		_, err := store.PostInternal(inbox.Personal(orchChatID), inbox.Message{
			From: rep.Project + " / " + rep.ChatName, Title: title, Body: rep.Summary,
			SenderChat: rep.ChatID, Status: rep.Outcome, TurnAt: turnAt,
		})
		return err
	}
}

// scrollbackDir is where panes keep their recent output: ~/.reck/scrollback
// (0700). Empty (none kept) when there is no home dir.
func scrollbackDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	return filepath.Join(home, ".reck", "scrollback")
}
