// Copyright 2026 Reza Jelveh
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bufio"
	"bytes"
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log"
	"maps"
	"mime"
	netmail "net/mail"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/fishman/notmutt/lib/xdg"

	"notmutt/compose"
	"notmutt/config"
	"notmutt/core"
	"notmutt/filter"
	"notmutt/i18n"
	"notmutt/lib/crypto"
	"notmutt/lib/mimeutil"
	"notmutt/mail"
	"notmutt/notmuch"
	"notmutt/setup"
	"notmutt/tui"
)

const lockBudget = 10 * time.Second

// pollWatchInterval is the external-poll stamp watch tick: how fast a
// headless `notmutt poll` reaches running clients. A stat per tick is
// cheap; the poll body is idempotent, so a stamp change costs N no-op
// revision brackets at most.
const pollWatchInterval = 5 * time.Second

//go:embed lua/templates/*.lua
var templateFS embed.FS

//go:embed aicommands/prompts/*.md
//go:embed aicommands/accounts/README.md
//go:embed aicommands/context/default.md
var aiSeedFS embed.FS

//go:embed ai.toml
var aiConfigSeed []byte

//go:embed crm.toml
var crmSeed []byte

//go:embed config.toml
var configSeed []byte

//go:embed notification.toml
var notificationSeed []byte

func Run() error {
	if len(os.Args) > 1 && os.Args[1] == "setup" {
		return setupAccounts()
	}
	if len(os.Args) > 1 && os.Args[1] == "poll" {
		return pollOnce()
	}
	if len(os.Args) > 1 && os.Args[1] == "attachments" {
		return attachmentsOnce()
	}
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		// the MCP stdio server (mcp.go): builds without the mcp+lua tags
		// answer with the stub's not-built-in error
		return serveMCP()
	}
	if len(os.Args) > 1 && os.Args[1] == "smime-verify" {
		return smimeVerifyOnce()
	}
	if len(os.Args) > 1 && os.Args[1] == "lua" {
		// the lua IPC client (lua_ipc.go): relays a chunk to a live
		// session over its unix socket - unconditional, needs no Lua
		return luaOnce(os.Args[2:])
	}
	seedFile(configDir(), "config.toml", configSeed)
	seedFile(configDir(), "notification.toml", notificationSeed)
	seedFile(configDir(), "ai.toml", aiConfigSeed)
	seedFile(configDir(), "crm.toml", crmSeed)
	seedAICommands(configDir())
	cfg, err := config.Load(configDir())
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	i18n.SetLanguage(cfg.UI.Language)
	me := cfg.MyAddrs()
	bus := core.NewBus()
	st := config.NewStore(cfg)
	for _, section := range config.LiveSections {
		section := section
		st.Subscribe(section, func() { bus.Publish(core.ConfigChanged{Section: section}) })
	}
	openDiagLog()
	go runDiagBus(bus)
	worker := notmuch.NewWorker(bus, notmuch.New(), lockBudget)
	// the walk worker is a SECOND notmuch handle for the long read walks
	// (refresh full-reloads, search tabs): interactive ops - categorize,
	// open, tag, apply - never queue behind a walk (the bug: one worker
	// held the single handle for 1.4-3.5s per full walk). It reopens its
	// own snapshot before every cycle (refresh.go), so the interactive
	// worker's writes are always visible to it.
	walkWorker := notmuch.NewWorker(bus, notmuch.New(), lockBudget)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go worker.Start(ctx)
	go walkWorker.Start(ctx)
	go watchConfig(ctx, configDir(), st, bus)

	// DB open check plus per-view query validation (spec section 3). The
	// empty path resolves inside the backend via `notmuch config get
	// database.path` (argv-only, F4); the handle stays open for the
	// process lifetime.
	if rpl, err := worker.Call(notmuch.Action{Kind: notmuch.ActOpen, Query: ""}); err != nil || rpl.Err != nil {
		return fmt.Errorf("notmuch open: %v %v", err, rpl.Err)
	}
	if rpl, err := walkWorker.Call(notmuch.Action{Kind: notmuch.ActOpen, Query: ""}); err != nil || rpl.Err != nil {
		return fmt.Errorf("notmuch walk open: %v %v", err, rpl.Err)
	}
	for name, v := range cfg.Views {
		rpl, err := worker.Call(notmuch.Action{Kind: notmuch.ActQuery, Query: v.Query, Limit: 1})
		if err != nil || rpl.Err != nil {
			return fmt.Errorf("view %q: query %q: %v %v", name, v.Query, err, rpl.Err)
		}
	}

	view := core.NewView(cfg.ActiveView, cfg.Views[cfg.ActiveView].Query)
	view.SetThreaded(cfg.Views[cfg.ActiveView].Threads)
	refresher := newRefresher(bus, walkWorker, view, 0)

	// views is the view registry: name -> view. Search tabs (the ctrl+f
	// seam) register under their query; a closed tab's entry lingers
	// until exit (bounded by the search-tab count, harmless).
	views := map[string]*core.View{view.ViewName(): view}

	cjob := newCacheJob(bus, worker, view, cachePath())
	go cjob.Run(ctx)

	groups := st.Config().TagGroupList()
	view.SetGroups(groups)
	b := st.Config().Index.Thread
	view.SetWindowBudget(b.MaxRows)
	af := st.Config().AttachFolder
	compose.SetFolderLimits(compose.FolderLimits{MaxFiles: af.MaxFiles, MaxDepth: af.MaxDepth})
	view.SetMsgDesc(b.Sort == "desc")
	// the thread-tail marks derive from the view rows (never an open);
	// the identity set is startup-captured
	view.SetMe(me)

	// the search tab (the ctrl+f key): the app configures the fresh
	// view like the main one (window budget, identity) and loads the
	// raw notmuch query into it; the query is the view's name, so its
	// events key per tab. A repeated query renames the new tab (a #N
	// suffix) so its events route to it, not the earlier tab.
	tui.SetSearchHandler(func(v *core.View) {
		if views[v.ViewName()] != nil {
			v.SetIdentity(v.ViewName()+" #"+strconv.Itoa(len(views)), v.ViewQuery())
		}
		v.SetGroups(groups)
		v.SetWindowBudget(b.MaxRows)
		v.SetMsgDesc(b.Sort == "desc")
		v.SetMe(me)
		// search results are flat: a raw query lists messages, never a
		// conversation tree
		v.SetThreaded(false)
		views[v.ViewName()] = v
		go runSearchQuery(walkWorker, bus, v)
	})

	// the notmuch mail root (argv-only, F4): ONE resolution for the
	// filter job, the fcc derivation, and the apply's move-after-tag. A
	// failure disables the filter job and leaves the fcc empty (skipped
	// on send) - the client still works.
	root, rootErr := mailRoot()
	if rootErr != nil {
		diag.Warn("filter: disabled", "err", rootErr.Error())
	}

	env := applyEnv{
		worker: worker, bus: bus, views: views, cfg: cfg, root: root, groups: groups,
		// the store's flag writes rename files unless it says otherwise
		flagSyncOff: !worker.FlagSync(),
	}

	tui.SetApplyHandler(func(v *core.View) {
		go func() {
			if err := applyStaged(v, env); err != nil {
				bus.Publish(core.JobError{Job: "apply", Err: err})
			}
			// the view changed either way (applied drops and baselines); a
			// partial failure still renders the succeeded entries
			bus.Publish(core.ViewDiff{View: v.ViewName()})
		}()
	})

	// open: the message set resolves rows-first from the views (the full
	// walk already loaded headers and paths - the open must not queue
	// behind the walk that owns the worker); the worker fetch (ActThread)
	// is the fallback for a thread in no view; openThread renders and the
	// TUI attaches on ThreadLoaded (R13 two-step). The one seam carries
	// every variant: the open key (preview=false marks read), the p
	// preview, and the re-opens (the v/html-plain toggle, ctrl+u source,
	// F link labels, h headers, attachment-back), distinguished by Mode.
	// RenderAuto = a fresh open: resolve per sender domain ([pager]
	// default-views - the domain is message data, only the fetch has it)
	// and verify S/MIME (R10). An explicit mode = a re-open of an
	// already-open message: no read-mark, no domain map, no S/MIME
	// re-verify (the verdict already rendered).
	tui.SetOpenHandler(func(req tui.OpenReq) {
		current := st.Config()
		dark, themeBG := current.HTMLDark()
		var defViews map[string]string
		if req.Mode == core.RenderAuto {
			defViews = maps.Clone(current.Pager.DefaultViews)
			if defViews == nil {
				defViews = map[string]string{}
			}
			defViews[""] = current.Pager.DefaultView
		}
		liveEnv := env
		liveEnv.cfg = current
		go openThread(liveEnv, req, defViews, dark, themeBG)
	})

	// the attachment view (the v dialog's enter) and save (the s key in
	// an attachment view): both re-extract the chosen attachment from
	// the thread's message on demand - ParseMessage never keeps
	// non-image part bytes, the demand path reads one part
	tui.SetAttachmentViewHandler(func(threadID, msgID string, ordinal int) {
		go viewAttachment(worker, bus, views, threadID, msgID, ordinal)
	})
	tui.SetAttachmentSaveHandler(func(threadID, msgID string, ordinal int, path string) {
		go saveAttachment(worker, bus, views, threadID, msgID, ordinal, path)
	})

	// the pager export (the E key): the generic export job, pdf the form
	// the key fires (export.go)
	tui.SetExportPdfHandler(func(threadID, msgID, path string) {
		go exportMessage(worker, bus, views, exportParams{
			threadID: threadID, msgID: msgID, target: path, form: "pdf", paper: cfg.Export.Paper,
		})
	})

	// the categorize hotkey (the index c key): the attachment-category
	// pass over the cursor thread's messages, published as
	// CategorizeResult (the save/skip lines for the log)
	tui.SetCategorizeHandler(func(threadID string) {
		go categorizeThread(worker, bus, threadID, &cfg)
	})

	// the remote image fetch (the load-remote-images mode): http(s)
	// srcs fetch ONLY on the key, capped and off the render path
	// (imgfetch.go). The tracking-pixel block travels with the config
	tui.SetImageFetchHandler(func(url string) {
		go fetchImage(bus, url, cfg.Pager.AllowTrackingImages)
	})

	// the signatures root (spec section 9): ONE path, both halves of
	// the send surface read the same tree - the app (default signature
	// in buildCompose) and the tui (the picker lists the files)
	sigDir = filepath.Join(configDir(), "signatures")
	tui.SetSignaturesDir(sigDir)

	// the Lua layer (R8): plugin files from <configdir>/lua, each
	// registering its body_render as a render transform. The adapter
	// compiles only under the lua build tag (the R12 pattern); default
	// builds run the no-op stub.
	setLuaLogBus(bus)
	loadLuaPlugins(filepath.Join(configDir(), "lua"), cfg.Lua.Network)

	// binding validation AFTER the plugin load: a binding may name a
	// plugin-registered action (default builds reject them - the stub
	// registry is empty)
	if err := validateBindings(&cfg); err != nil {
		return err
	}

	// the Lua action seams (R8): the dispatch fallthrough invokes
	// actions by name, the plugin-key fallback by key + area; both run
	// on their own goroutine and publish LuaResult
	tui.SetPluginActionSource(func() map[string]bool { return pluginActionNames() })
	tui.SetPluginKeyBoundSource(func(key, area string) bool { return luaKeyBound(key, area) })
	tui.SetLuaActionHandler(func(action, threadID string) {
		go runLuaAction(action, threadID, bus, &cfg, worker)
	})
	tui.SetLuaKeyHandler(func(key, area, threadID string) {
		go runLuaBind(key, area, threadID, bus, &cfg, worker)
	})
	tui.SetLuaCommandHandler(func(command, threadID string) {
		go runLuaCommand(command, threadID, bus, &cfg, worker)
	})

	// AI commands (the A key): the picker lists the prompt files from
	// <configdir>/ai; running one fetches the thread, builds the declared
	// context, streams into the summary pager, and drafts a compose when
	// the command drafts one
	tui.SetAICommandSource(aiCommandList)
	tui.SetAICommandHandler(func(name, threadID, extra string) {
		go runAICommand(name, threadID, extra, bus, cfg, worker, root)
	})

	// the CRM follow-up workflow ([crm]): crmWire builds the configured
	// provider's client and pulls on the refresh key - a dormant no-op in
	// builds without the lua && crm tags (crm_engine_stub.go). The pull
	// source and the row-action handler gate the TUI queue surface open and
	// route its a/d/x dispatches; the stub variants keep the surface closed.
	tui.SetCrmPullSource(crmPullSource)
	tui.SetCrmActionHandler(crmRowAction)
	tui.SetCrmAIPromptSource(crmPromptList)
	tui.SetCrmAICommandHandler(func(name string, c core.CrmContact, extra string) {
		go runCrmPrompt(bus, cfg, root, name, c, extra)
	})
	crmWire(ctx, bus, worker, cfg, root)

	// attach commands: config tables register first, then Lua plugin
	// registrations (per-plugin load order) - both land in the registry;
	// the TUI reads it through the seam
	loadConfigAttachCommands(cfg)
	tui.SetAttachCommandSource(func() []tui.AttachCommand { return attachCommandSnapshot() })

	// the link opener (the pager F key): a mailto: link opens a compose
	// dialogue (the TUI attaches the tab), everything else goes to the
	// config's opener argv with the url appended (F4 - argv only, never
	// shell-interpolated), a missing config opens with xdg-open.
	// Fire-and-forget: the opener detaches its viewer and returns.
	tui.SetOpenLinkHandler(func(url string) {
		current := st.Config()
		if strings.HasPrefix(strings.ToLower(url), "mailto:") {
			state, err := mailtoCompose(current, root, url)
			if err != nil {
				diag.Warn("mailto", "err", err.Error())
				return
			}
			state.ID = fmt.Sprintf("%d", time.Now().UnixNano())
			bus.Publish(compose.ToEvent(state))
			return
		}
		argv := current.Opener
		if len(argv) == 0 {
			argv = []string{"xdg-open"}
		}
		exec.Command(argv[0], append(argv[1:], url)...).Start()
	})

	// reply: the app prefills the dialogue (account detection, parse,
	// default signature) and publishes ComposeOpened - the TUI attaches
	// the tab
	tui.SetReplyHandler(func(msg *core.Message, mode string) {
		go func(current config.Config) {
			state, err := replyPrefill(current, view, worker, msg, mode, root)
			if err != nil {
				diag.Warn("reply", "err", err.Error())
				bus.Publish(core.JobError{Job: "reply", Err: err})
				return
			}
			if state == nil {
				return
			}
			state.ID = fmt.Sprintf("%d", time.Now().UnixNano())
			bus.Publish(compose.ToEvent(state))
		}(st.Config())
	})

	// resume-draft: the app parses the stored draft back into a dialogue
	// (account detection, faithful body) and publishes ComposeOpened -
	// the TUI attaches the tab. A non-draft row is a silent no-op.
	tui.SetResumeHandler(func(msg *core.Message) {
		go func(current config.Config) {
			state, err := resumePrefill(current, view, worker, msg, root)
			if err != nil {
				diag.Warn("resume", "err", err.Error())
				bus.Publish(core.JobError{Job: "resume", Err: err})
				return
			}
			if state == nil {
				return
			}
			state.ID = fmt.Sprintf("%d", time.Now().UnixNano())
			bus.Publish(compose.ToEvent(state))
		}(st.Config())
	})

	// send: the app runs the send job on its own goroutine; SendResult
	// closes the tab or keeps it failed
	tui.SetSendHandler(func(state compose.State) {
		liveEnv := env
		liveEnv.cfg = st.Config()
		go sendJob(liveEnv, view, state)
	})
	tui.SetPGPKeyRequestHandler(func(tabID string) {
		current := st.Config()
		go func(command string) {
			keys, err := crypto.NewPGP(command).SecretKeys()
			e := core.PGPKeysLoaded{TabID: tabID, Err: err}
			for _, key := range keys {
				e.Labels = append(e.Labels, key.Label)
				e.IDs = append(e.IDs, key.ID)
			}
			bus.Publish(e)
		}(current.Crypto.GPGCommand)
	})
	tui.SetScheduleHandler(func(st compose.State, at string) {
		go scheduleJob(bus, worker, view, cfg, root, st, at)
	})
	tui.SetScheduledListHandler(func() []tui.ScheduledEntry {
		return scheduledList(cfg)
	})
	tui.SetScheduledEditHandler(func(id string) {
		editScheduled(bus, cfg, root, id)
	})

	// the scheduled-mail loop (resume + cadence): the startup check
	// delivers mail that came due while the client was closed; the tick
	// covers mail due during the session. The spool lock serializes
	// concurrent instances - a mail is never delivered twice.
	go runScheduler(ctx, env, view)

	// draft: the abort confirm's d key - a local write, runs inline;
	// the error keeps the composition open
	tui.SetDraftHandler(func(st compose.State) error {
		return saveDraft(bus, worker, view, cfg, root, st)
	})
	tui.SetAccountSwitchHandler(func(d *compose.State) {
		switchAccount(st.Config(), root, d)
	})

	// address completion: the compose Tab trigger (lazy, debounced in
	// the TUI) harvests the sender corpus once; the result lands as
	// AddressIndex on the bus
	tui.SetAddressRequestHandler(func() {
		go func() {
			rpl, err := worker.Call(notmuch.Action{Kind: notmuch.ActAddresses, Query: "*"})
			if err != nil || rpl.Err != nil {
				return
			}
			bus.Publish(core.AddressIndex{Addrs: rpl.Addrs})
		}()
	})

	// the filter job (R2): the poll's classification pipeline; a root
	// resolution failure disables it - the poll degrades to the
	// refresher's plain new.
	var fj *filterJob
	if rootErr == nil {
		fj = newFilterJob(bus, worker, st, root, view.Name)
	}

	go runRefresher(ctx, bus, worker, refresher, st, fj)
	// the task loop owns background-task cancellation (the task view):
	// CancelTask from the TUI kills the running sync, independent of
	// the refresher's poll select - a blocking sync never stalls it.
	go taskLoop(ctx, bus.Subscribe())

	// the new-mail notification (R2 side effect): the filter job's
	// completion event, live runs only - a dry-run report is review
	// noise, not a delivery. The backend resolves once at startup
	// (auto-detected by default); the payload is the count plus the
	// priority subjects (F6: subjects only).
	go func() {
		backend := resolveNotifyBackend(st.Config(), notifyDaemonReachable)
		ch := bus.Subscribe()
		for e := range ch {
			if d, ok := e.(core.FilterDone); ok && !d.DryRun {
				go func(cfg config.Config) {
					notifyImportant(cfg, backend, d.Important)
					notifyNewMail(cfg, backend, d.Notify, d.Priority)
				}(st.Config())
			}
		}
	}()

	// the picker and prompt round trips (R8): the TUI publishes the
	// results, this subscriber resumes the Lua action blocked on its
	// waiter
	go func() {
		ch := bus.Subscribe()
		for e := range ch {
			if p, ok := e.(core.PickerResult); ok {
				deliverPickerResult(p)
			}
			if p, ok := e.(core.PromptResult); ok {
				deliverPromptResult(p)
			}
		}
	}()

	// the lua IPC socket (R8, roadmap item 6): the `notmutt lua` client's
	// door into the live session. ctx-bound like every server above; a
	// busy socket (a second client) is logged and skipped, never fatal.
	wireLuaIPC(ctx, bus, worker, &cfg)

	busCh := bus.Subscribe()
	// The loop owns the screen (tcell, record 23): keys and resizes
	// come from its event channel, the model's EventCmd re-arms the
	// bus. The loop paints on ShouldRender, so the model's 8ms frame
	// tick IS the paint cadence.
	quitCh := make(chan struct{})
	go func() {
		<-ctx.Done()
		close(quitCh)
	}()
	tui.SetFileDirState(statePath())
	return tui.Run(tui.New(view, busCh, cfg.Bindings, cfg.TagActions, bus, st, cfg.UI), quitCh)
}

// BodyRenderHook is the render-transform boundary (R8's Lua layer
// registers adapters here, decision record 20): a transform on the
// thread's rendered lines, run on the async open job under the chain
// deadline, seeing F1-clean plain text (pre-styling), never raw mail.
type BodyRenderHook func(ctx context.Context, lines []core.Line) ([]core.Line, error)

var renderHooks []BodyRenderHook

// renderHookBudget bounds one transform chain. A hook that exceeds it
// drops its output and the render falls back to the un-hooked lines -
// the pager never blocks on a plugin. The context carries the deadline:
// a gopher-lua adapter can wire it to SetContext as the kill switch.
var renderHookBudget = time.Second

// RegisterBodyRenderHook registers a thread-render transform. The
// round trip is free with no hooks registered: applyBodyRenderHooks is
// a no-op, and openThread's hot path never touches a context.
func RegisterBodyRenderHook(fn BodyRenderHook) {
	renderHooks = append(renderHooks, fn)
}

// applyBodyRenderHooks runs the registered transforms in order under
// one chain deadline. A hook that errors or overruns the budget stops
// the chain and falls back to the lines it received (F6: only the error
// is logged, never content).
func applyBodyRenderHooks(lines []core.Line) []core.Line {
	if len(renderHooks) == 0 {
		return lines
	}
	ctx, cancel := context.WithTimeout(context.Background(), renderHookBudget)
	defer cancel()
	for _, h := range renderHooks {
		out, err := h(ctx, lines)
		if err != nil {
			log.Printf("body render hook: %v", err)
			return lines
		}
		lines = out
	}
	return lines
}

// RefreshCtx is the pre-poll context a refresh hook sees (R8's Lua
// layer): the active view and, when the view is an account view, the
// account tag and the account's config name (the mbsync channel). A
// plain view (inbox, archive, ...) carries empty Account fields.
type RefreshCtx struct {
	View        string
	Account     string // account tag, "" when the view is not an account view
	AccountName string // account config key, "" likewise
}

// RefreshHook is the pre-poll boundary: a hook run before the poll body,
// returning an argv command to run first (e.g. mbsync <account>). The
// client runs the argv argv-only (F4) and waits for it before the poll
// proceeds - the account-refresh pattern (sync, then index). The argv is
// user-configured, never mail content.
type RefreshHook func(ctx context.Context, rc RefreshCtx) ([]string, error)

var refreshHooks []RefreshHook

// refreshHookBudget bounds one refresh hook. A hook that exceeds it is
// killed and its command is skipped - a wedged plugin must not stall the
// poll loop.
var refreshHookBudget = time.Second

// RegisterRefreshHook registers a pre-poll transform. The round trip is
// free with no hooks registered: applyRefreshHooks is a no-op.
func RegisterRefreshHook(fn RefreshHook) {
	refreshHooks = append(refreshHooks, fn)
}

// applyRefreshHooks runs the registered hooks in order under one
// deadline; the first non-empty argv wins (the refresh key's semantics:
// one command, then the poll). A hook error or a deadline kill degrades
// to a plain poll - the client never stalls on a plugin.
func applyRefreshHooks(rc RefreshCtx) []string {
	if len(refreshHooks) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), refreshHookBudget)
	defer cancel()
	for _, h := range refreshHooks {
		argv, err := h(ctx, rc)
		if err != nil {
			log.Printf("refresh hook: %v", err)
			continue
		}
		if len(argv) > 0 {
			return argv
		}
	}
	return nil
}

// refreshCtxFor resolves the refresh context for the active view: an
// account view is a tag query keyed by the account tag (deriveAccountViews),
// so a view named by an account tag IS that account's view. The account
// name (config key) is what the mbsync channel is called.
func refreshCtxFor(cfg config.Config, view string) RefreshCtx {
	rc := RefreshCtx{View: view}
	for name, a := range cfg.Accounts {
		if a.Tag(name) == view {
			rc.Account = a.Tag(name)
			rc.AccountName = name
			break
		}
	}
	return rc
}

// openThread renders the opened message and publishes ThreadLoaded
// (R13 two-step: content loads on open only; the render + transforms
// run on this async job, never the TUI's event path). The message set
// resolves rows-first from the registered views - the full walk already
// loaded headers and paths and owns the worker for seconds, so an open
// must not queue behind it - with the worker fetch the fallback for a
// thread in no view. The render narrows to msgID, a bare open to the
// thread's first. A full open (preview=false) marks the message read
// with an ActTag -unread (R1 - read is a tag; the refresh cycle
// reconciles it into the view). A tag failure keeps the thread open
// (the render already succeeded) and surfaces as a JobError.
func openThread(env applyEnv, req tui.OpenReq, defViews map[string]string, dark bool, themeBG string) {
	bus, worker := env.bus, env.worker
	threadID, msgID := req.ThreadID, req.MsgID
	msgs := threadFromViews(env.views, threadID)
	if msgs == nil {
		var err error
		msgs, err = fetchMsgs(worker, threadID, msgID)
		if err != nil {
			bus.Publish(core.ThreadLoaded{ThreadID: threadID, MsgID: msgID, Preview: req.Preview, Origin: req.Origin, Err: err})
			return
		}
	}
	idx := 0
	if msgID != "" {
		for i, m := range msgs {
			if m.ID == msgID {
				idx = i
				break
			}
		}
	}
	if len(msgs) > 0 {
		msgs = []core.Message{msgs[idx]}
	}
	msgID = ""
	if len(msgs) > 0 {
		msgID = msgs[0].ID
	}
	// A row's cached path goes stale the instant a tag op renames the file
	// or a move relocates it, and the seam's repoint is a separate round
	// trip this open can outrun (the render reads rows before any worker
	// call). Resolve the file from notmuch before anything opens it, and
	// repoint the rows on the way.
	if msgID != "" {
		if paths := refreshPaths(worker, env.views, msgID); len(paths) > 0 {
			msgs[0].Paths = paths
		}
	}
	mode := req.Mode
	if mode == core.RenderAuto {
		mode = openViewMode(defViews, msgs)
		// an html-only message's plain render is the html structure with
		// colors stripped, so the open default upgrades it to the html
		// view (an explicit plain mapping cannot prefer content that
		// does not exist)
		if mode == core.RenderPlain && len(msgs) > 0 && len(msgs[0].Paths) > 0 {
			if parsed, err := mail.ParseMessage(msgs[0].Paths[0]); err == nil && mail.ViewMime(parsed, core.RenderPlain) == "text/html" {
				mode = core.RenderHTML
			}
		}
	}
	// Crypto verification/decryption runs on this existing open goroutine.
	// PGP/MIME decoded bytes stay in memory and never replace mailbox files.
	var smime *core.SMIMEStatus
	var pgp *core.PGPStatus
	var decoded []byte
	if len(msgs) > 0 && len(msgs[0].Paths) > 0 {
		smime = verifySMIME(env.cfg.Crypto, msgs[0].Paths[0])
		if raw, candidate, readErr := readPGPMessage(msgs[0].Paths[0]); readErr != nil {
			bus.Publish(core.ThreadLoaded{ThreadID: threadID, MsgID: msgID, Preview: req.Preview, Origin: req.Origin, Err: readErr})
			return
		} else if candidate {
			var status crypto.PGPStatus
			var handled bool
			decoded, status, handled, readErr = crypto.DecodePGPMIME(crypto.NewPGP(env.cfg.Crypto.GPGCommand), raw)
			if readErr != nil {
				bus.Publish(core.ThreadLoaded{ThreadID: threadID, MsgID: msgID, Preview: req.Preview, Origin: req.Origin, Err: readErr})
				return
			}
			if handled {
				pgp = &core.PGPStatus{Encrypted: status.Encrypted, Signed: status.Signed, Valid: status.Valid, Signer: status.Signer, Err: status.Err}
			}
		}
	}
	var lines []core.Line
	var mime string
	var links []string
	var err error
	if pgp != nil {
		lines, mime, links, err = mail.RenderMessageBytes(decoded, msgs[0], mode, req.Headers, req.Width, req.LabelLinks, dark, themeBG, req.Images, req.ImgSizes)
	} else {
		lines, mime, links, err = mail.RenderThread(msgs, mode, req.Headers, req.Width, req.LabelLinks, dark, themeBG, req.Images, req.ImgSizes)
	}
	if err != nil {
		bus.Publish(core.ThreadLoaded{ThreadID: threadID, MsgID: msgID, Preview: req.Preview, Origin: req.Origin, Err: err})
		return
	}
	lines = applyBodyRenderHooks(lines)
	bus.Publish(core.ThreadLoaded{ThreadID: threadID, MsgID: msgID, Preview: req.Preview, RenderMode: mode, Headers: req.Headers, LinkLabels: req.LabelLinks, Images: req.Images, Refine: req.Refine, Origin: req.Origin, Links: links, Mime: mime, Lines: lines, SMIME: smime, PGP: pgp})
	// the read mark names the opened message, never the whole thread
	if !req.Preview && msgID != "" {
		if err := env.tagWrite(msgID, []core.TagOp{{Tag: "unread"}}, false); err != nil {
			bus.Publish(core.JobError{Job: "open", Err: fmt.Errorf("mark read %s: %w", msgID, err)})
		}
	}
}

func readPGPMessage(path string) ([]byte, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	probe, err := io.ReadAll(io.LimitReader(f, 64<<10))
	f.Close()
	if err != nil {
		return nil, false, err
	}
	reader := textproto.NewReader(bufio.NewReader(bytes.NewReader(probe)))
	header, err := reader.ReadMIMEHeader()
	if err != nil {
		return nil, false, nil
	}
	typ, params, err := mime.ParseMediaType(header.Get("Content-Type"))
	if err != nil || (!strings.EqualFold(typ, mimeutil.MultipartEncrypted.String()) && !strings.EqualFold(typ, mimeutil.MultipartMixed.String())) {
		return nil, false, nil
	}
	candidate := strings.EqualFold(typ, mimeutil.MultipartEncrypted.String()) && strings.EqualFold(params["protocol"], mimeutil.PGPEncrypted.String())
	if strings.EqualFold(typ, mimeutil.MultipartMixed.String()) {
		candidate = bytes.Contains(bytes.ToLower(probe), []byte("content-type: "+mimeutil.PGPEncrypted.String()))
	}
	if !candidate {
		return nil, false, nil
	}
	f, err = os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, crypto.MaxMessageBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > crypto.MaxMessageBytes {
		return nil, false, fmt.Errorf("pgp: message exceeds %d MiB", crypto.MaxMessageBytes>>20)
	}
	return data, true, nil
}

// verifySMIME detects an S/MIME signature in the opened message and verifies
// it against the configured roots (R10), mapping the verdict for the bus. It
// returns nil when the message is not S/MIME-signed or unreadable - nothing
// to report, the pager shows no banner.
func verifySMIME(cfg config.Crypto, path string) *core.SMIMEStatus {
	sig, err := mail.ParseSignature(path)
	if err != nil || sig == nil {
		return nil
	}
	v, err := crypto.New(cfg.CAFile, cfg.UseSystemPool)
	if err != nil {
		return &core.SMIMEStatus{Present: true, Err: err.Error()}
	}
	res, err := v.Verify(sig.CMS, sig.Content)
	if err != nil {
		return &core.SMIMEStatus{Present: true, Err: err.Error()}
	}
	return &core.SMIMEStatus{Present: true, Valid: res.Valid, Signer: res.Signer, Revoked: res.Revoked, Checked: res.Checked}
}

// findMsg locates the opened message in the thread fetch by id; the
// thread's first when no id rode the request. A stale id (the message
// moved between the index fetch and the open) keeps the pager
// functional on the first message.
func findMsg(msgs []core.Message, msgID string) (core.Message, bool) {
	if msgID != "" {
		for _, msg := range msgs {
			if msg.ID == msgID {
				return msg, true
			}
		}
	}
	if len(msgs) == 0 {
		return core.Message{}, false
	}
	return msgs[0], true
}

// threadFromViews resolves the thread's message set from the
// registered views (rows-first): the full walk already loaded headers
// and paths, and the walk owns the worker for seconds, so the read
// seams (open, render toggle, attachment handlers) must not queue
// behind it. The walk's rows are the same header-cache data an
// ActThread fetch returns, so a walk-resident thread renders without
// any worker round trip. nil when the thread is in no view (a closed
// tab's pager, a view reset race): the caller falls back to the fetch.
func threadFromViews(views map[string]*core.View, threadID string) []core.Message {
	for _, v := range views {
		if msgs := v.ThreadMsgs(threadID); msgs != nil {
			out := make([]core.Message, len(msgs))
			for i, m := range msgs {
				out[i] = *m
			}
			return out
		}
	}
	return nil
}

// fetchMsgs is the worker fallback for a thread in no view. A flat-view
// open carries a message id as its thread id - notmuch's thread:<tid>
// matches nothing for it, so the message-id case resolves by id.
func fetchMsgs(worker workerAPI, threadID, msgID string) ([]core.Message, error) {
	rpl, err := worker.Call(notmuch.Action{Kind: notmuch.ActThread, ThreadID: threadID})
	if err != nil {
		return nil, err
	}
	if rpl.Err != nil {
		return nil, rpl.Err
	}
	if len(rpl.Msgs) == 0 && msgID != "" {
		rpl, err := worker.Call(notmuch.Action{Kind: notmuch.ActSnapshots, Paths: []string{msgID}})
		if err != nil {
			return nil, err
		}
		if rpl.Err != nil {
			return nil, rpl.Err
		}
		return rpl.Msgs, nil
	}
	return rpl.Msgs, nil
}

// extractAttachment reads the opened message's ordinal-th attachment
// bytes and type - the shared demand path of the view and save seams
// (one file open per demand, never held in memory). The message
// resolves rows-first from the views; the worker fetch is the fallback
// for a thread in no view (like openThread). foundID is the message
// actually used: the reply identity must match the pager's.
func extractAttachment(worker workerAPI, views map[string]*core.View, threadID, msgID string, ordinal int) (name, typ string, data []byte, foundID string, err error) {
	msgs := threadFromViews(views, threadID)
	if msgs == nil {
		msgs, err = fetchMsgs(worker, threadID, msgID)
		if err != nil {
			return "", "", nil, msgID, err
		}
	}
	msg, ok := findMsg(msgs, msgID)
	if !ok || len(msg.Paths) == 0 {
		return "", "", nil, msgID, fmt.Errorf("no message path")
	}
	name, typ, data, err = mail.ExtractAttachment(msg.Paths[0], ordinal)
	return name, typ, data, msg.ID, err
}

// viewAttachment serves the v dialog's enter: extract + render the
// chosen attachment to pager lines and publish AttachmentLoaded - the
// TUI swaps the pager content until back re-opens the message. A
// matching mailcap copiousoutput entry replaces the bytes with its
// preview text (a pdf renders as pdftotext, never as bytes); a preview
// failure is an error, not a fallback to the raw dump.
func viewAttachment(worker workerAPI, bus *core.Bus, views map[string]*core.View, threadID, msgID string, ordinal int) {
	name, typ, data, foundID, err := extractAttachment(worker, views, threadID, msgID, ordinal)
	if err != nil {
		bus.Publish(core.AttachmentLoaded{ThreadID: threadID, MsgID: foundID, Err: err})
		return
	}
	if argv, ok := previewMailcap(typ); ok {
		if out, err := mail.RunPreview(argv, data); err != nil {
			bus.Publish(core.AttachmentLoaded{ThreadID: threadID, MsgID: foundID, Err: err})
			return
		} else {
			data = out
		}
	}
	bus.Publish(core.AttachmentLoaded{ThreadID: threadID, MsgID: foundID, Ordinal: ordinal, Name: name, Lines: mail.RenderAttachment(data)})
}

// previewMailcap resolves an attachment type to its mailcap preview
// command: the built-in defaults (a pdf previews as pdftotext text)
// plus the user's <configdir>/mailcap overrides by type.
func previewMailcap(typ string) ([]string, bool) {
	mc := mail.DefaultMailcap()
	if b, err := os.ReadFile(filepath.Join(configDir(), "mailcap")); err == nil {
		mc.Parse(b)
	}
	return mc.PreviewCommand(typ)
}

// saveAttachment serves the s key in an attachment view: extract the
// attachment and write it to the path (0600, F5); the result rides
// AttachmentSaved for the status line.
func saveAttachment(worker workerAPI, bus *core.Bus, views map[string]*core.View, threadID, msgID string, ordinal int, path string) {
	_, _, data, _, err := extractAttachment(worker, views, threadID, msgID, ordinal)
	if err != nil {
		bus.Publish(core.AttachmentSaved{Path: path, Err: err})
		return
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		bus.Publish(core.AttachmentSaved{Path: path, Err: err})
		return
	}
	bus.Publish(core.AttachmentSaved{Path: path})
}

// openViewMode resolves the open key's default view. A sender-domain rule
// overrides Pager.DefaultView; malformed senders use the configured default.
func openViewMode(defViews map[string]string, msgs []core.Message) core.RenderMode {
	if defViews == nil {
		return core.RenderPlain
	}
	view := defViews[""]
	if len(msgs) > 0 {
		if domain := senderDomain(msgs[0].Author); domain != "" {
			if configured, ok := defViews[domain]; ok {
				view = configured
			}
		}
	}
	if view == "html" {
		return core.RenderHTML
	}
	return core.RenderPlain
}

// senderDomain extracts the address part's domain, lowercased (the
// lookup is case-insensitive); an unparseable From has no domain and
// keeps the plain default.
func senderDomain(from string) string {
	a, err := netmail.ParseAddress(from)
	if err != nil || a.Address == "" {
		return ""
	}
	if _, d, ok := strings.Cut(a.Address, "@"); ok {
		return strings.ToLower(d)
	}
	return ""
}

// runRefresher is the refresh loop: the poll ticker refreshes the view
// at the [refresh] interval (R2/R3 - the poll is the trigger for the
// user's classification pipeline, so the cadence is configurable,
// default 20 min). The manual refresh key publishes RefreshRequested,
// which runs the same poll body. With the filter job enabled it owns
// `notmuch new` (the revision bracket + delta classification); its
// ActNew's WorkerDone cycles the view, and a post-ActNew cycle catches
// the lastmod bumps of the classification tags. Disabled, the poll
// runs a plain `notmuch new` here. A [refresh] config change re-arms
// the ticker; other sections reach onConfig.
func runRefresher(ctx context.Context, bus *core.Bus, worker workerAPI, r *refresher, st *config.Store, fj *filterJob) {
	ch := bus.Subscribe()
	// interval 0 = the automatic poll is off (a nil channel never fires
	// in the select); the refresh key still polls on demand
	var tickCh <-chan time.Time
	var ticker *time.Ticker
	if st.Config().Refresh.Interval > 0 {
		ticker = time.NewTicker(refreshInterval(st))
		defer ticker.Stop()
		tickCh = ticker.C
	}
	// pollRunning gates the sync exec to one in flight (single-flight):
	// a poll while a sync runs absorbs the re-trigger - the sync's
	// completion continuation covers the latest active view. Only the
	// refresher goroutine reads or writes it (poll and the SyncDone
	// case), so it needs no lock.
	pollRunning := false
	afterSync := func() {
		if fj != nil && st.Config().Filter.Enabled {
			// the filter job owns `notmuch new`; the view cycle comes
			// from its ActNew's WorkerDone
			go fj.run()
			return
		}
		if rpl, err := worker.Call(notmuch.Action{Kind: notmuch.ActNew}); err != nil || rpl.Err != nil {
			// a backend without a New path (ErrUnsupported) degrades to
			// the revision refresh, which picks up external new runs
			if !errors.Is(err, notmuch.ErrUnsupported) && !errors.Is(rpl.Err, notmuch.ErrUnsupported) {
				diag.Warn("notmuch new", "err", fmt.Sprintf("%v %v", err, rpl.Err))
			}
		}
		r.cycle()
	}
	poll := func() {
		// the pre-poll hook (R8's Lua layer): an account view's refresh
		// can run a sync command first (mbsync <account>) - the argv is
		// run argv-only (F4), then the poll proceeds so notmuch new
		// indexes what the sync delivered. The sync runs as a
		// cancellable task (the task view lists it; a cancel kills the
		// process via exec.CommandContext) and ASYNC: the exec must not
		// hold the refresher's event loop, or a view switch
		// (ConfigChanged -> onConfig) stalls behind a minutes-long
		// mbsync. The completion publishes SyncDone; the select's
		// SyncDone case runs the new+cycle continuation on this
		// goroutine, so cycle and onConfig stay serialized on the
		// shared view pointer.
		rc := refreshCtxFor(st.Config(), r.view.Name)
		if argv := applyRefreshHooks(rc); len(argv) > 0 {
			if pollRunning {
				return
			}
			pollRunning = true
			label := "sync"
			if rc.Account != "" {
				label = "sync " + rc.Account
			}
			tctx, cancel := context.WithCancel(ctx)
			t := registerTask(bus, label, cancel)
			go func() {
				err := exec.CommandContext(tctx, argv[0], argv[1:]...).Run()
				if tctx.Err() != nil {
					completeTask(bus, t.ID, true, nil) // a user cancel, not a failure
					diag.Warn("refresh hook", "sync cancelled", label)
				} else {
					completeTask(bus, t.ID, false, err)
					if err != nil {
						diag.Warn("refresh hook", "err", err.Error())
					}
				}
				bus.Publish(core.SyncDone{})
			}()
			return
		}
		if pollRunning {
			return // a sync's completion covers this poll's new+cycle
		}
		afterSync()
	}
	// the external-poll stamp: `notmutt poll` from another process
	// touches it after a successful run; this watcher runs the poll
	// body on change, so every open instance displays the update. A
	// stat per tick is the cheapest wake-up signal - an unchanged
	// stamp costs nothing.
	stamp := pollStampPath()
	last, err := os.Stat(stamp)
	var stampMtime time.Time
	if err == nil {
		stampMtime = last.ModTime()
	}
	watch := time.NewTicker(pollWatchInterval)
	defer watch.Stop()
	// the initial load runs in this event-loop goroutine: cycle and
	// onConfig are serialized by construction - the store's first view
	// change cannot race the startup walk
	r.cycle()
	for {
		select {
		case <-ctx.Done():
			return
		case <-watch.C:
			fi, err := os.Stat(stamp)
			if err == nil && !fi.ModTime().Equal(stampMtime) {
				stampMtime = fi.ModTime()
				poll()
			}
		case <-tickCh:
			poll()
		case e := <-ch:
			switch e := e.(type) {
			case core.RefreshRequested:
				poll()
			case core.SyncDone:
				pollRunning = false
				afterSync()
			case core.WorkerDone:
				r.cycle()
			case core.ConfigChanged:
				if e.Section == "refresh" {
					if ticker != nil {
						ticker.Reset(refreshInterval(st))
					} else if st.Config().Refresh.Interval > 0 {
						ticker = time.NewTicker(refreshInterval(st))
						defer ticker.Stop()
						tickCh = ticker.C
					}
				}
				r.onConfig(st, e)
			}
		}
	}
}

// refreshInterval is the [refresh] poll cadence as a duration (the
// config value is minutes - mbsync syncs in minutes, never seconds).
func refreshInterval(st *config.Store) time.Duration {
	return time.Duration(st.Config().Refresh.Interval) * time.Minute
}

// setupAccounts is the `notmutt setup` subcommand: resolve the
// notmuch mail root from the CLI config (argv-only, F4), detect the
// accounts by their folder structure (the merged template set), and
// write the generated config next to config.toml as accounts.toml
// (0600, F5). Detection reads directory names only, never mail
// content.
func setupAccounts() error {
	root, err := mailRoot()
	if err != nil {
		return fmt.Errorf("setup: resolve database.path: %w", err)
	}
	cfg, err := config.Load(configDir())
	if err != nil {
		log.Printf("setup: config %s: %v", configDir(), err)
	}
	accs, err := setup.Detect(root, mergedTemplates(cfg.Setup.Templates))
	if err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	// the physical resolution (the mover's own machinery): each matched
	// account's hard-tag folders resolve against the real tree BEFORE
	// anything is written - an account that resolves nothing fails
	// setup.
	resolved, err := resolveSetupFolders(root, accs)
	if err != nil {
		return err
	}
	var matched, unmatched []string
	for _, a := range accs {
		if a.Template == "" {
			unmatched = append(unmatched, a.Name)
		} else {
			matched = append(matched, fmt.Sprintf("%s (%s)", a.Name, a.Template))
		}
	}
	dir := configDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	seedTemplates(dir)
	path := filepath.Join(dir, "accounts.toml")
	if err := os.WriteFile(path, []byte(setup.Generate(accs)), 0600); err != nil {
		return fmt.Errorf("setup: write %s: %w", path, err)
	}
	fmt.Printf("setup: accounts: %s\n", strings.Join(matched, ", "))
	for _, a := range accs {
		if lines, ok := resolved[a.Name]; ok {
			fmt.Printf("setup: %s: %s\n", a.Name, strings.Join(lines, " "))
		}
	}
	fmt.Printf("setup: no template match: %s\n", strings.Join(unmatched, ", "))
	fmt.Printf("setup: wrote %s\n", path)
	return nil
}

// resolveSetupFolders resolves each matched account's hard-tag folders
// against the physical tree through the mover's own machinery
// (Candidates + ResolveFolder - first existing wins, else the first
// candidate, the sync tool creates the folder). An account whose
// folders resolve to nothing fails setup. Returns per-account sorted
// "tag=path" lines with absolute paths.
func resolveSetupFolders(root string, accs []setup.Account) (map[string][]string, error) {
	out := map[string][]string{}
	for _, a := range accs {
		if a.Template == "" {
			continue
		}
		acc := config.Account{Folder: &a.Name, Folders: a.Folders}
		tags := make([]string, 0, len(a.Folders))
		for tag := range a.Folders {
			tags = append(tags, tag)
		}
		sort.Strings(tags)
		var lines []string
		for _, tag := range tags {
			cs := filter.Candidates(acc, tag)
			if len(cs) == 0 {
				continue
			}
			resolved := filter.ResolveFolder(root, acc.Tag(a.Name), cs)
			lines = append(lines, tag+"="+filepath.Join(root, resolved))
		}
		if len(lines) == 0 {
			return nil, fmt.Errorf("setup: %s: no folder resolves - its tag folders are missing", a.Name)
		}
		out[a.Name] = lines
	}
	return out, nil
}

// seedFile writes name to <dir> on first load (write-if-absent - a
// user's file survives every restart, so a broken or missing seed never
// clobbers an edit). The seeds are comment-forward templates: config.toml
// ships only the [refresh] interval with the account and pager surfaces
// commented; ai.toml denies by default until filled in. Both are valid
// loads (strict load stays green on a fresh install).
func seedFile(dir, name string, data []byte) {
	path := filepath.Join(dir, name)
	if _, err := os.Stat(path); err == nil {
		return
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		log.Printf("setup: seed %s: %v", name, err)
		return
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		log.Printf("setup: seed %s: %v", name, err)
	}
}

// seedTemplates copies the shipped example templates to
// <configdir>/lua/templates on the first setup run: the place users
// copy from to add a provider shape (a contributed template overrides
// the built-in of the same name, R2). Never overwrites an existing
// file - a customized layout stays untouched, missing files fill in.
func seedTemplates(dir string) {
	dst := filepath.Join(dir, "lua", "templates")
	if err := os.MkdirAll(dst, 0700); err != nil {
		log.Printf("setup: seed templates: %v", err)
		return
	}
	entries, err := fs.ReadDir(templateFS, "lua/templates")
	if err != nil {
		log.Printf("setup: seed templates: %v", err)
		return
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		path := filepath.Join(dst, e.Name())
		if _, err := os.Stat(path); err == nil {
			continue
		}
		src, err := fs.ReadFile(templateFS, "lua/templates/"+e.Name())
		if err != nil {
			continue
		}
		if err := os.WriteFile(path, src, 0600); err != nil {
			log.Printf("setup: seed template %s: %v", e.Name(), err)
		}
	}
}

// seedAICommands writes the built-in AI prompt files into <dir>/ai on
// first load (write-if-absent - a user's edits survive every restart).
// The prompts land in ai/prompts (the default prompts), the accounts/
// README documents the per-account folder layout, and context/ carries
// the global default context.
func seedAICommands(dir string) {
	dst := filepath.Join(dir, "ai")
	if err := os.MkdirAll(filepath.Join(dst, "accounts"), 0700); err != nil {
		log.Printf("setup: seed ai commands: %v", err)
		return
	}
	for _, sub := range []string{"prompts", "accounts", "context"} {
		if sub != "" {
			if err := os.MkdirAll(filepath.Join(dst, sub), 0700); err != nil {
				log.Printf("setup: seed ai commands: %v", err)
				return
			}
		}
		entries, err := fs.ReadDir(aiSeedFS, filepath.Join("aicommands", sub))
		if err != nil {
			log.Printf("setup: seed ai commands: %v", err)
			return
		}
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			path := filepath.Join(dst, sub, e.Name())
			if _, err := os.Stat(path); err == nil {
				continue
			}
			src, err := fs.ReadFile(aiSeedFS, filepath.Join("aicommands", sub, e.Name()))
			if err != nil {
				continue
			}
			if err := os.WriteFile(path, src, 0600); err != nil {
				log.Printf("setup: seed ai command %s: %v", e.Name(), err)
			}
		}
	}
}

// mergedTemplates is the detection set: the built-ins (the lua build
// evaluates the embedded template files, default builds the Go
// fallback), then the OPT-IN contributed Lua templates from
// <configdir>/lua/templates - only the names in active load, sorted by
// name. A loaded Lua template replaces the built-in of the same name
// (the R2 preset override rule).
func mergedTemplates(active []string) []setup.Template {
	base := builtinTemplates()
	if len(base) == 0 {
		base = setup.Templates
	}
	out := make([]setup.Template, 0, len(base)+1)
	seen := map[string]bool{}
	for _, t := range base {
		out = append(out, t)
		seen[t.Name] = true
	}
	var add []setup.Template
	for _, t := range luaTemplates(configDir(), active) {
		if !seen[t.Name] {
			add = append(add, t)
			continue
		}
		for i := range out {
			if out[i].Name == t.Name {
				out[i] = t
				break
			}
		}
	}
	sort.Slice(add, func(i, j int) bool { return add[i].Name < add[j].Name })
	return append(out, add...)
}

func configDir() string {
	if p := os.Getenv("NOTMUTT_CONFIG"); p != "" {
		return p
	}
	base := xdg.ConfigHome()
	if base == "" {
		return "notmutt"
	}
	return filepath.Join(base, "notmutt")
}

// statePath is the client-state file (XDG state): non-derived,
// survives cache clears - the file chooser's last directory.
func statePath() string {
	return filepath.Join(xdg.StateHome(), "notmutt", "state.toml")
}

func cachePath() string {
	if base := xdg.CacheHome(); base == "" {
		return "mime-cache.db"
	}
	return filepath.Join(xdg.CacheHome(), "notmutt", "mime-cache.db")
}

// pollSpec is the poll command's run mode: a fixed (from, to] window
// replays a stored diff (the reproducibility harness - the revision
// moves with every new run, so reruns pin the window instead of
// recapturing it), and apply overrides the dry-run config for this run
// only, the config file untouched.
type pollSpec struct {
	apply     bool
	from, to  uint64
	windowed  bool
	reconcile bool // fresh runs classify (L, cur]; indexWrite's own-bracket classify leaves this false
}

// parsePollSpec reads the poll flags: --apply (one-shot live override
// of the dry-run config) and --from/--to (replay a fixed lastmod
// window without a new run or a revision capture).
func parsePollSpec(args []string) (pollSpec, error) {
	var spec pollSpec
	seen := map[string]bool{}
	fs := flag.NewFlagSet("poll", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // the parse error surfaces once, via the caller
	fs.BoolVar(&spec.apply, "apply", false, "apply the diff, overriding the dry-run config for this run")
	fs.Uint64Var(&spec.from, "from", 0, "replay a fixed lastmod window (with -to)")
	fs.Uint64Var(&spec.to, "to", 0, "replay a fixed lastmod window (with -from)")
	if err := fs.Parse(args); err != nil {
		return spec, err
	}
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	if seen["from"] != seen["to"] {
		return spec, errors.New("poll: --from and --to must be given together")
	}
	spec.windowed = seen["from"]
	if spec.windowed && spec.from > spec.to {
		return spec, errors.New("poll: --from must not exceed --to")
	}
	return spec, nil
}

// pollOnce is the headless poll (`notmutt poll [--apply] [--from N
// --to N]`): the same poll body as the client's interval and the
// in-TUI refresh key, run outside the client for scripts and cron.
// The filter owns `notmuch new` when enabled; a disabled filter
// degrades to a plain new. Dry-run config is honored - the first runs
// against a real mailbox are always dry; --apply overrides it for one
// run. --from/--to replay a stored lastmod window without touching
// notmuch (see the reproducibility harness, scripts/poll-repro.sh). A
// successful run touches the poll stamp, waking every running client's
// refresher so they display the update.
func pollOnce() error {
	spec, err := parsePollSpec(os.Args[2:])
	if err != nil {
		return err
	}
	cfg, err := config.Load(configDir())
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	bus := core.NewBus()
	worker := notmuch.NewWorker(bus, notmuch.New(), lockBudget)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go worker.Start(ctx)
	if rpl, err := worker.Call(notmuch.Action{Kind: notmuch.ActOpen, Query: ""}); err != nil || rpl.Err != nil {
		return fmt.Errorf("notmuch open: %v %v", err, rpl.Err)
	}
	root := ""
	if cfg.Filter.Enabled {
		root, err = mailRoot()
		if err != nil {
			return fmt.Errorf("poll: %w", err)
		}
	}
	line, diff, err := runPoll(worker, cfg, root, spec)
	if err != nil {
		return err
	}
	fmt.Println(line)
	for _, l := range diff {
		fmt.Println(l)
	}
	return nil
}

// runPoll is the poll body behind `notmutt poll`: the summary line,
// the reviewable per-entry diff, and the stamp that wakes running
// clients. Shared with the tests; pollOnce resolves the worker and the
// mail root, runPoll decides. A fixed-window spec replays a stored
// lastmod bracket without touching notmuch - no new run, no revision
// capture - so the output must reproduce the stored diff exactly.
func runPoll(worker workerAPI, cfg config.Config, root string, spec pollSpec) (string, []string, error) {
	if !cfg.Filter.Enabled {
		if spec.windowed {
			return "", nil, errors.New("poll: the filter is disabled, no window to replay")
		}
		if rpl, err := worker.Call(notmuch.Action{Kind: notmuch.ActNew}); err != nil || rpl.Err != nil {
			return "", nil, fmt.Errorf("notmuch new: %v %v", err, rpl.Err)
		}
		if err := touchPollStamp(); err != nil {
			return "", nil, err
		}
		return "poll: notmuch new (filter disabled)", nil, nil
	}
	if spec.apply {
		cfg.Filter.DryRun = false // one-shot: the config file stays untouched
	}
	if !spec.windowed {
		spec.reconcile = true // the poll reconciles (L, cur], not just new mail
	}
	rep, mr, win, err := pollDiff(worker, cfg, root, spec, nil)
	if err != nil {
		return "", nil, fmt.Errorf("poll: %w", err)
	}
	if win == "" {
		return "poll: no new mail", nil, nil
	}
	// the stamp means "state changed, wake the clients": a fresh capture
	// saw the revision move; a windowed replay writes only when applying
	if !spec.windowed || !rep.DryRun {
		if err := touchPollStamp(); err != nil {
			return "", nil, err
		}
	}
	mode := "applied"
	if rep.DryRun {
		mode = "dry-run"
	}
	moved, skipped := moveCounts(mr)
	summary := fmt.Sprintf("poll: %s: %s: %d entries, %d moved, %d skipped", mode, win, len(rep.Entries), moved, skipped)
	return summary, pollDiffLines(rep, mr), nil
}

// pollDiff classifies the poll's window. Three modes:
//   - windowed: replay the fixed (from, to] bracket of a stored diff;
//     the repro harness, no new run, no floor.
//   - reconcile (fresh): index new mail, then classify (L, cur] on the
//     database revision - the poll owns classification, whatever moved
//     the revision since L gets the folder rules run on it.
//   - bracket (fresh, indexWrite): classify only this run's own new
//     discovery bracket, never touching L.
//
// Returns the window as the summary reports it; an empty window means
// no classification pass.
func pollDiff(worker workerAPI, cfg config.Config, root string, spec pollSpec, progress func(done, total int)) (*filter.Report, *filter.MoveReport, string, error) {
	if spec.windowed {
		return runClassify(worker, cfg, root, spec.from, spec.to, progress)
	}
	if spec.reconcile {
		return pollReconcile(worker, cfg, root, progress)
	}
	pre, cur, ok, err := freshCapture(worker)
	if err != nil {
		return nil, nil, "", err
	}
	if !ok {
		return nil, nil, "", nil
	}
	return runClassify(worker, cfg, root, pre, cur, progress)
}

// freshCapture runs notmuch new and returns the (pre, cur] lastmod
// bracket its own indexing discovered. ok is false when nothing was
// indexed or the backend has no New path (ErrUnsupported degrades to a
// no-op poll, as today).
func freshCapture(worker workerAPI) (pre, cur uint64, ok bool, err error) {
	rpl, err := worker.Call(notmuch.Action{Kind: notmuch.ActNew})
	if err != nil || rpl.Err != nil {
		if !errors.Is(err, notmuch.ErrUnsupported) && !errors.Is(rpl.Err, notmuch.ErrUnsupported) {
			return 0, 0, false, fmt.Errorf("new: %v %v", err, rpl.Err)
		}
		return 0, 0, false, nil
	}
	return rpl.Pre, rpl.Rev, rpl.Rev > rpl.Pre, nil
}

// runClassify runs the engine and the mover over the fixed (pre, cur]
// bracket and renders the window label.
func runClassify(worker workerAPI, cfg config.Config, root string, pre, cur uint64, progress func(done, total int)) (*filter.Report, *filter.MoveReport, string, error) {
	rep, mr, err := classifyDelta(worker, cfg, root, pre, cur, progress)
	if err != nil {
		return rep, mr, "", err
	}
	return rep, mr, fmt.Sprintf("%d..%d", pre, cur), nil
}

// pollReconcile is the reconciling fresh poll: index new mail (its
// files' lastmod must land inside the window), read the persisted L
// floor (absent -> baseline to this new run's pre, so a first run
// classifies only the fresh discovery and never backfills), and
// classify (L, cur]. An applied run persists the post-run revision as
// the new L - the classify's own tag/path writes advanced the revision
// past cur, and persisting the higher value keeps those messages out of
// the next poll's window. A dry run leaves L where it is so the
// reviewer keeps seeing the full pending set. cur == L (a quiet
// mailbox) classifies nothing, exactly as the old cur == pre gate.
func pollReconcile(worker workerAPI, cfg config.Config, root string, progress func(done, total int)) (*filter.Report, *filter.MoveReport, string, error) {
	rpl, err := worker.Call(notmuch.Action{Kind: notmuch.ActNew})
	if err != nil || rpl.Err != nil {
		if !errors.Is(err, notmuch.ErrUnsupported) && !errors.Is(rpl.Err, notmuch.ErrUnsupported) {
			return nil, nil, "", fmt.Errorf("new: %v %v", err, rpl.Err)
		}
		return nil, nil, "", nil // no New path: no bracket, no reconcile
	}
	L, have := readLastClassify()
	if !have {
		L = rpl.Pre
	}
	curRpl, err := worker.Call(notmuch.Action{Kind: notmuch.ActRevision})
	if err != nil || curRpl.Err != nil {
		return nil, nil, "", fmt.Errorf("revision: %v %v", err, curRpl.Err)
	}
	cur := curRpl.Rev
	if cur <= L {
		return nil, nil, "", nil // nothing mutated since L: the quiet poll
	}
	rep, mr, err := classifyDelta(worker, cfg, root, L, cur, progress)
	if err != nil {
		return rep, mr, "", err
	}
	if !rep.DryRun {
		if final, err := worker.Call(notmuch.Action{Kind: notmuch.ActRevision}); err == nil && final.Err == nil {
			if err := writeLastClassify(final.Rev); err != nil {
				diag.Warn("last-classify", "err", err.Error())
			}
		} else {
			diag.Warn("reconcile", "floor", "revision read failed")
		}
	}
	return rep, mr, fmt.Sprintf("%d..%d", L, cur), nil
}

// pollDiffLines renders the reviewable diff: per entry, the resolved
// tag ops and the first path's move decision - what-would-happen (a
// live run reports the same). Paths only, never ids or subjects (F6).
// Capped deterministically like the diag lines, so replayed outputs
// compare byte-identical.
const pollDiffLineCap = 100

func pollDiffLines(rep *filter.Report, mr *filter.MoveReport) []string {
	byFrom := map[string]filter.MoveEntry{}
	for _, m := range mr.Moves {
		byFrom[m.From] = m
	}
	var lines []string
	n := 0
	for _, e := range rep.Entries {
		ops := make([]string, 0, len(e.Ops))
		for _, op := range e.Ops {
			if op.Add {
				ops = append(ops, "+"+op.Tag)
			} else {
				ops = append(ops, "-"+op.Tag)
			}
		}
		path := ""
		if len(e.Paths) > 0 {
			path = e.Paths[0]
		}
		line := strings.TrimSpace(strings.Join(ops, " ") + "  " + path)
		if m, ok := byFrom[path]; ok {
			if m.To != "" {
				line += "  ->  " + m.To
			} else if m.Skip != "" {
				line += "  (skip: " + m.Skip + ")"
			}
		}
		lines = append(lines, line)
		if n++; n >= pollDiffLineCap {
			lines = append(lines, fmt.Sprintf("# %d more entries", len(rep.Entries)-n))
			break
		}
	}
	return lines
}

// pollStampPath is the cross-process poll signal: `notmutt poll`
// touches the stamp after a successful run; every running client's
// refresher watches its mtime and runs the poll body on change. Any
// number of instances pick the update up within one watch tick.
func pollStampPath() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return "poll-stamp"
	}
	return filepath.Join(base, "notmutt", "poll-stamp")
}

func touchPollStamp() error {
	p := pollStampPath()
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return fmt.Errorf("poll stamp: %w", err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("poll stamp: %w", err)
	}
	return f.Close()
}

// validateBindings checks the loaded bindings against the per-context
// action vocabulary (R9): every value must be a builtin action of its
// context, a plugin-registered action (the Lua registry, any context),
// or a declared tag action (index context only), no tag action may
// shadow an index builtin name, and every tag action must be
// referenced by at least one binding. Runs after loadLuaPlugins - the
// plugin action set must be in hand.
func validateBindings(cfg *config.Config) error {
	used := map[string]bool{}
	for context, km := range cfg.Bindings {
		for key, action := range km {
			if tui.Actions[context][action] {
				continue
			}
			if strings.HasPrefix(action, "goto-") {
				// a view switch: the view name rides in the action
				// (goto-<view>; the per-account keys derive at load)
				if _, ok := cfg.Views[strings.TrimPrefix(action, "goto-")]; !ok {
					return fmt.Errorf("bindings.%s: key %q: %q: no such view", context, key, action)
				}
				continue
			}
			if pluginActionNames()[action] {
				continue
			}
			if context != "index" {
				return fmt.Errorf("bindings.%s: key %q: unknown action %q", context, key, action)
			}
			if _, ok := cfg.TagActions[action]; !ok {
				return fmt.Errorf("bindings.%s: key %q: unknown action %q", context, key, action)
			}
			used[action] = true
		}
	}
	for name := range cfg.TagActions {
		if tui.Actions["index"][name] {
			return fmt.Errorf("tag action %q collides with a builtin action", name)
		}
		if !used[name] {
			return fmt.Errorf("tag action %q is not bound", name)
		}
	}
	return nil
}
