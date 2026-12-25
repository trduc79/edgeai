// edgeai: let an AI drive your existing Microsoft Edge profile over the Chrome
// DevTools Protocol. No browser extension, no Node, no third-party Go modules.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"edgeai/internal/browser"
	"edgeai/internal/cdp"
	"edgeai/internal/cmds"
	"edgeai/internal/envfile"
	"edgeai/internal/hub"
	"edgeai/internal/mcp"
	"edgeai/internal/nativemsg"
)

var version = "0.6.0"

// commit is the git commit this exe was built from; build.ps1 sets it (-X main.commit=...). Without it
// (go build, go run) it falls back to what Go stamped into the binary.
var commit = ""

func buildCommit() string {
	if commit != "" {
		return commit
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		rev, dirty := "", false
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				rev = s.Value
			case "vcs.modified":
				dirty = s.Value == "true"
			}
		}
		if len(rev) > 8 {
			rev = rev[:8]
		}
		if rev != "" {
			if dirty {
				rev += "+local"
			}
			return rev
		}
	}
	return "unknown"
}

const usage = `edgeai %s - drive your existing Edge (real profile) over CDP, no extension.

Usage: edgeai [global flags] <command> [args]

Orchestrator (every edgeai of a user shares ~/.edgeai; 3 processes, one master, the others take over if it dies):
  serve                       start the group (any command also starts it when none runs). --idle 30m = stop
                              after inactivity (default 0 = never); --nodes N group size; --foreground = run one node here
                              --port N (EDGEAI_PORT overrides) = port of the master's API (default: any free port).
                              A running orchestrator is reused; if it listens elsewhere that is an error,
                              unless --force: then it is stopped and restarted on the new port
  stop                        clean stop of the whole group (Edge and its tabs stay open)
  session                     master pid, nodes alive, running profiles
  portal                      open the web portal: overview, caches (read / purge), playground for tabs
                              and commands (--no-open = just print the link)
  profiles-migrate [--yes]    move the clones from %%LOCALAPPDATA%%\EdgeAIControl to ~/.edgeai/profiles (closes
                              their Edge first). Without --yes it only shows the plan
  profiles                    running profiles, clones made before, your Edge profiles you could clone
  profile-open <name|attach|clone>
                              start/reuse a known profile; attach = your own Edge (one Allow prompt);
                              clone --profile "Profile 1" [--text <name>] --yes = copy it once and start it
  --use <name>                EDGEAI_PROFILE: which orchestrator profile this command is for
  doctor                      check this machine and say what is wrong and how to fix it: Edge
                              policy, Edge executable, ATTACH/CLONE debug port, orchestrator
                              group, portal and remembered profiles. Read-only (--channel,
                              --endpoint, --user-data-dir pick what to check). Exits 1 on a
                              [fail] item, so scripts can test it

Commands:
  mcp                         run as an MCP stdio server (for Claude Desktop, VS Code, Cursor...)
  status                      connect and print Edge version / mode / endpoint
  tabs                        list tabs (index, id, title, url)
  select <tab>                set the default tab and bring it to front
  open [url]                  open a new tab
  close [tab]                 close a tab
  goto <url>                  navigate
  back                        history back
  snapshot [limit]            headings + interactive elements with [ref] numbers; flags pop-ups
  text                        visible page text  (--selector CSS = only those elements,
                              --main = main content only, --max N chars, -1 = all)
  query <css> [attr...]       read-only: matching elements' tag/text/href/value/id (+attrs; "html" = outerHTML)
                              (--limit N elements, default 50; --chars N text per element, default 300)
  click <target>              real mouse click  (target = ref "12" | "text=Next" | CSS selector)
                              refuses if a pop-up covers it and lists the pop-up's buttons (--force to click anyway)
  type [target] <text>        replace input content; no target = the focused element (--submit to press Enter, --append to keep content)
  press <key>                 e.g. Enter, Escape, Control+A
  scroll [dy]                 wheel scroll (default 600, negative = up)
  wait <target> [ms]          wait for an element
  dialog accept|dismiss [txt] answer a blocking alert/confirm/prompt
  screenshot [file.png]       (--full for full page)
  eval <js> | --file x.js     run JavaScript (expression, or statements with return; await ok).
                              Prints {ok,type,value,console,error}; --max N caps the value size

Slack on the web (app.slack.com, read-only; opens the browser client, never the desktop app):
  slack [status]              which Slack tab is used, workspace, open channel, signed in
  slack open [workspaceId]    open a Slack tab (sign in once if asked)
  slack channels [filter]     sidebar: channels and DMs with id, kind, section, unread, muted
  slack read [channel]        messages as a transcript; channel = name | id (C..., D...). --limit N
                              (default 50), --since 2d, --pages N older loads, --thread <id> = one
                              thread (the id is shown on messages that have replies), --json
  slack search <query>        Slack search box: message hits with channel, author, time, id
  slack find <text>           scan the recent sidebar channels/DMs for text (--chats N, --since)
  --preserve-read-status      slack/teams read|find, mail read: what was unread before is marked unread
                              again afterwards (opening it marks it read). Slack: from its first unread
                              message; Teams: the chat; Outlook: the message

Microsoft Teams (personal teams.live.com/v2, work teams.cloud.microsoft), read-only:
  teams [status]              which Teams tab is used, account type, signed-in user
  teams open personal|work    open a Teams tab (sign in once if asked)
  teams chats [filter]        chats (and, in work Teams, channels with their team), most recent
                              first (--limit N, default 30)
  teams read [chat]           messages as a transcript; chat = index | id | name (a chat or a
                              channel), or the one open now (--limit N newest, default 50;
                              --since 2025-01-31|7d loads back to that date; --pages N extra
                              history loads; --thread <postId> = a channel post's whole thread; --json)
  teams search <query>        Teams search box (--kind messages|people|files..., default
                              messages; --limit N, default 25)
  teams find <text>           scan the recent chats' history in the page, case/accent-insensitive
                              (--chats N recent chats, default 10; --since; --limit N per chat)
  --account personal|work picks the Teams tab when both are open.

Outlook mail on the web (outlook.cloud.microsoft/mail; never sends or deletes; "move" is the only change and needs --yes):
  mail [status]               which Outlook tab is used, signed in, open folder. Every mail command opens a
                              collapsed mailbox section first: --mailbox <email words>, else the first below Favorites
  mail open [work|personal]   open an Outlook tab (work = outlook.cloud.microsoft, personal = outlook.live.com)
  mail folders [filter]       folder pane: index, name, path, items, unread (--all expands collapsed
                              mailboxes and folders first, then collapses them again)
  mail list [folder]          messages, newest first: index, id, from, subject, time, unread, attachments
                              (--folder X, --limit N default 25, --unread, --since 2025-01-31|7d)
  mail read [index|id|text]   a message with its conversation as a transcript (--json); empty = the open one.
                              Opening an unread message can mark it read, per your Outlook setting
  mail search <query>         Outlook's search box in the open folder (--folder X; from:, subject:,
                              hasattachments:yes work); same options as list
  mail markread|markunread <index|id|text> [--folder source] [--yes]
  mail flag|unflag <index|id|text> [--folder source] [--yes]
                              change one message without opening it (row buttons). Without --yes they
                              only preview. Not in the Drafts folder
  mail mkfolder <name> [--parent X] [--to-mailbox Y] [--yes]
                              create a folder (top level, or a subfolder of --parent). It expands and lists
                              every folder first and refuses a name that already exists in the mailbox.
                              Without --yes it only checks. There is no rename or delete
  mail move <index|id|text> --to <folder> [--to-mailbox X] [--folder source] [--yes]
                              move one message to a folder of this or another mailbox (names from
                              "mail folders"). Without --yes it only previews: nothing is moved

CyberArk web automation (configured with EDGEAI_CYBERARK_URL):
  cyberark open               open the configured accounts page and follow its SAML sign-in redirect
  cyberark accounts           list account rows with Connect or Request actions
  cyberark connect <account>  preview connecting to the account identified by index or text
                              --yes actually requests the RDP download (no password is read).
                              If several machines are offered, use --vm <name>; otherwise the
                              names are returned for the user to choose
  cyberark request <account>  preview requesting access for an account whose action is Request
                              --yes opens Request Connection, fills --reason, selects all
                              remote machines, and requests from now through two days later
                              at the same half-hour slot. Use --vm when a machine is required
  cyberark run <account> --yes full stealth flow: wait for manual sign-in, connect,
                              then Keep and verify one new allowlisted RDP in the hidden
                              edge://downloads tab; falls back to goui only if that page fails
  downloads                   list Edge's hidden edge://downloads items, warnings and actions
  downloads keep <file> --yes  click Keep for one exact/unique allowlisted warning item

Power BI on the web (app.powerbi.com; reads, and changes slicers: view state only, never saved; no exports):
  powerbi [status]            which Power BI tab is used, signed in, report and page open
  powerbi bookmarks [query]   your bookmarked Power BI pages (index, title, kind, folder)
  powerbi open <bookmark>     open a bookmarked page (index or words) or a Power BI URL in a new tab
                              (--tab X reuses that tab) and wait until the report has rendered
  powerbi pages               reports of the open app and pages of the open report
  powerbi read [page]         the page as text: slicer selections, cards, tables, chart labels,
                              filters (--json). page = index or name from 'pages';
                              --report <index|name> switches report first. Waits for rendering
  powerbi slicers             the page's slicers: index, caption, kind (list, dropdown, buttons,
                              date, range) and current selection (--json)
  powerbi slicer <index|name> values
                              the options of a list/dropdown/button slicer and which are selected
  powerbi slicer <index|name> set|add|remove <value>...
                              select exactly these / add to / remove from the selection. Values match
                              by text (exact, then contains); long lists are scrolled
  powerbi slicer <index|name> clear
                              remove the selection (needs the slicer's "Clear selections" button)
  powerbi slicer <index|name> range <from> <to>
                              date or number range slicer: type the values in the format the slicer
                              shows (see 'slicers'); "-" keeps one side. Shows the selection before and after
  powerbi drill               the page's charts and tables: which have a hierarchy (drill down on/off,
                              which controls are enabled)
  powerbi drill <visual> up|next|expand
                              Drill up one level / go to the next level / expand all down one level.
                              visual = index from 'drill' or words of its title or type
  powerbi drill <visual> mode on|off
                              the Drill down toggle
  powerbi drill <visual> points
                              the chart's clickable data points (index, series, label)
  powerbi drill <visual> down <words>
                              drill into a data point named by words in its series and label (a matrix:
                              its row headers, e.g. 2026). Words are always text, never an index.
                              By index instead: down --index <n> (or -i <n>), n from 'points'
                              (--text <words> is the same as the bare words). Shows the visual
                              before and after
  powerbi fields [page]       which fields (table and column or measure) each visual uses: its field
                              wells. Needs the Edit view, which reports inside an app do not have, so
                              for an app report it opens the workspace copy (groups/<ws>/reports/<id>)
                              in a new tab. It switches that report to Editing and back; it never saves
  powerbi fields --all        every page of the report, then a summary of which visuals use which table
                              and column (can take several minutes)
  --refresh (-Z)              powerbi model and fields: the result is cached (by model id and report id) and
                              served from the cache next time with no browser steps; this reads again and
                              overwrites. A read that hit its time limit is not cached
  --jobs N, --job-queue-timeout D
                              mcp: slow tools (powerbi model, fields) run as background jobs, at most N at
                              once across all edgeai processes (env EDGE_JOBS, default 2); a job waits in a
                              queue up to D (env EDGE_JOB_QUEUE_TIMEOUT, default 10m). Each MCP session and
                              job gets a window of its own and holds the tabs it uses (others are refused);
                              idle extra windows close after EDGEAI_WINDOW_IDLE (default 5m), one always
                              stays. EDGEAI_SHARED_WINDOW=1 turns the window isolation off
  powerbi cache [clear <all|id|text>]
                              list what is cached (when read, what), or remove entries
  powerbi measures [table]    every measure of the semantic model, grouped by table (a table name or part of
                              one limits it; --table X does the same). --dax (-A) adds each measure's DAX
                              expression, read by selecting the measure in the model's Model view (formula
                              bar). Names come from the model read (cached); DAX is cached per model id
                              too, --refresh reads again. Every measure has a home table in Power BI; the
                              output also names the tables that hold only measures. --json
  powerbi measure <name> [--table X]
                              the DAX of the measure(s) with that name (exact match first, else contains)
  powerbi refresh             check that the model's Refresh > Data is available; starts nothing. With
                              --yes it clicks Data (only Data: never Schema, never Schema and data)
  powerbi refresh schedule    the model's refresh schedule (Refresh > Schedule refresh), read-only
  powerbi refresh history     past refreshes, newest first: type, start, end, status, message and the
                              refresh id (UUID). --limit N (default 10), --all. Details of finished
                              refreshes are cached per model by id, so later reads open only new or
                              running ones; --refresh opens them all again. --json
  powerbi lineage [item|workspace]
                              the Lineage dropdown of the model's Model view, read-only. item (default): the
                              model with the reports that use it and what feeds it. workspace: the
                              workspace's lineage page, with the data sources (Snowflake, Excel, ...) and the
                              arrows between them. --json
  powerbi model               the semantic model behind the report: tables with their columns, measures
                              and hierarchies, and the relationships (which column of which table links
                              to which, cardinality, filter direction, active). It clicks "View semantic
                              model" in the Home ribbon (report switched to Editing and back; an app
                              report uses its workspace copy), reads the read-only Model view in a new
                              tab, and closes that tab. If Microsoft asks which account, it picks the
                              --login-email one (default: the profile's account). Never saves. --json
                              for the structured result. Also reads a Model view tab that is already open
  --login-email <email>       EDGE_LOGIN_EMAIL: for Teams, Outlook and Power BI. When the app lands on
                              Microsoft's "Pick an account" screen, click the tile of this account. Default:
                              the email the browser profile is signed in with (--profile / last used).
                              Never types credentials; any other sign-in step stops with "SIGN-IN NEEDED"
                              for you to finish
  (screenshot --tab X shows the page itself; sign the profile in to Power BI once)

Bookmarks (Edge favorites, read from the profile's Bookmarks file; Edge need not run to list):
  bookmarks [query]           list bookmarks: index, title, url, folder, added; query = words
                              that must all appear in title/url/folder (--limit N, default 50)
  bookmarks open <index|text> open one in the target tab (--new-tab for a new tab); text must
                              match one bookmark, else the matches are listed with their index
  --profile <folder>          EDGE_PROFILE: profile folder (Default, "Profile 1"); default = last used

Every action (goto, back, click, type, press) prints feedback: url, title, navigated,
HTTP status, newTab (auto-selected), dialog, pageErrors, warnings and a "next" hint.

Global flags (or env vars):
  --tab <index|id>            target tab (default: selected tab)
  --channel stable|beta|dev|canary   EDGE_CHANNEL
  --user-data-dir <dir>       EDGE_USER_DATA_DIR  (clone-mode profile copy)
  --endpoint <ws://...|http://127.0.0.1:9222>  EDGE_CDP_ENDPOINT
  --no-session                connect directly, without the orchestrator
  --allow-eval                expose edge_evaluate in MCP mode (EDGE_ALLOW_EVAL=1)
  --on-dialog accept|dismiss|leave   answer JS dialogs that an action opens (EDGEAI_ON_DIALOG).
                              Default: leave when a session is running (answer later with
                              'dialog'), dismiss otherwise (a new connection cannot see an older dialog)

Short forms (-t 3 is --tab 3; a value goes in the next argument, or -t=3; -h is help):
  Instance   -t --tab  -c --channel  -d --user-data-dir  -e --endpoint  -O --no-session
             -E --allow-eval  -D --on-dialog  -g --foreground  -I --idle  -v --version
  Output     -j --json  -w --full  -N --max  -L --limit  -C --chars  -q --selector  -M --main
             -F --file  -s --submit  -P --append  -x --force
  Teams      -W --account  -S --since  -G --pages  -k --kind  -n --chats  -H --thread
  Mail       -f --folder  -u --unread  -m --mailbox  -R --parent  -o --to  -B --to-mailbox
             -a --all  -y --yes
  CyberArk   --auth-timeout 5m  --download-timeout 90s
  Browser    -p --profile  -T --new-tab
  Power BI   -r --report  -l --login-email  -i --index  -X --text  -Z --refresh  -A --dax  -Q --table

How Edge must be running (pick one):
  ATTACH: in your normal Edge open edge://inspect/#remote-debugging and tick
          "Allow remote debugging for this browser instance".
  CLONE:  scripts\Start-EdgeClone.ps1 (copies your profile, starts it with a debug port).
`

func main() {
	if _, err := envfile.LoadNearest(); err != nil {
		fmt.Fprintln(os.Stderr, "edgeai: load .env:", err)
		os.Exit(1)
	}
	// When Edge launches us as a native-messaging host it passes the calling
	// extension's origin (chrome-extension://ID/) as an argument; `nativehost`
	// also forces this mode for manual testing. Enter the stdio loop and exit.
	if isNativeHost(os.Args[1:]) {
		runNativeHost()
		return
	}

	fs := flag.NewFlagSet("edgeai", flag.ExitOnError)
	fs.Usage = func() { fmt.Fprintf(os.Stderr, usage, version) }
	tab := fs.String("tab", "", "")
	channel := fs.String("channel", "", "")
	udd := fs.String("user-data-dir", "", "")
	endpoint := fs.String("endpoint", "", "")
	allowEval := fs.Bool("allow-eval", os.Getenv("EDGE_ALLOW_EVAL") == "1", "")
	submit := fs.Bool("submit", false, "")
	appendText := fs.Bool("append", false, "")
	full := fs.Bool("full", false, "")
	force := fs.Bool("force", false, "")
	mainOnly := fs.Bool("main", false, "")
	maxChars := fs.Int("max", 0, "")
	file := fs.String("file", "", "")
	limit := fs.Int("limit", 0, "")
	chars := fs.Int("chars", 0, "")
	selector := fs.String("selector", "", "")
	onDialog := fs.String("on-dialog", os.Getenv("EDGEAI_ON_DIALOG"), "")
	noSession := fs.Bool("no-session", false, "")
	idle := fs.Duration("idle", 0, "")
	foreground := fs.Bool("foreground", false, "")
	hubProfile := fs.String("use", os.Getenv("EDGEAI_PROFILE"), "")
	noOpen := fs.Bool("no-open", false, "")
	nodes := fs.Int("nodes", hub.GroupSize, "")
	preserveRead := fs.Bool("preserve-read-status", false, "")
	portFlag := fs.Int("port", 0, "")
	showVersion := fs.Bool("version", false, "")
	account := fs.String("account", "", "")
	since := fs.String("since", "", "")
	pages := fs.Int("pages", 0, "")
	kind := fs.String("kind", "", "")
	nChats := fs.Int("chats", 0, "")
	asJSON := fs.Bool("json", false, "")
	thread := fs.String("thread", "", "")
	profile := fs.String("profile", os.Getenv("EDGE_PROFILE"), "")
	jobs := fs.Int("jobs", 0, "")
	dax := fs.Bool("dax", false, "")
	tableOnly := fs.String("table", "", "")
	jobQueue := fs.Duration("job-queue-timeout", 0, "")
	newTab := fs.Bool("new-tab", false, "")
	folder := fs.String("folder", "", "")
	unread := fs.Bool("unread", false, "")
	moveTo := fs.String("to", "", "")
	toMailbox := fs.String("to-mailbox", "", "")
	yes := fs.Bool("yes", false, "")
	authTimeout := fs.Duration("auth-timeout", 5*time.Minute, "")
	downloadTimeout := fs.Duration("download-timeout", 90*time.Second, "")
	var downloadExtensions, downloadPatterns []string
	fs.Func("extension", "allowed download extension; repeatable", func(v string) error {
		downloadExtensions = append(downloadExtensions, v)
		return nil
	})
	fs.Func("pattern", "allowed download filename regex; repeatable", func(v string) error {
		downloadPatterns = append(downloadPatterns, v)
		return nil
	})
	all := fs.Bool("all", false, "")
	refresh := fs.Bool("refresh", false, "")
	parent := fs.String("parent", "", "")
	mailbox := fs.String("mailbox", "", "")
	report := fs.String("report", "", "")
	loginEmail := fs.String("login-email", "", "")
	var pointIndex string
	fs.StringVar(&pointIndex, "index", "", "")
	pointText := fs.String("text", "", "")
	vm := fs.String("vm", "", "")
	reason := fs.String("reason", "", "")

	// Allow flags anywhere: split argv into flags and positionals.
	var flagArgs, pos []string
	boolFlags := map[string]bool{"allow-eval": true, "submit": true, "append": true, "full": true, "force": true,
		"main": true, "no-session": true, "foreground": true, "version": true, "help": true, "h": true, "json": true, "new-tab": true, "unread": true, "yes": true, "all": true, "refresh": true, "dax": true}
	// Short forms (-t 3 is --tab 3): aliases of the same value, so every flag type works.
	for long, short := range shortFlags {
		if f := fs.Lookup(long); f != nil {
			fs.Var(f.Value, short, "")
		}
	}
	// Flags that take no value (so the next argument is not swallowed), long and short alike.
	fs.VisitAll(func(f *flag.Flag) {
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			boolFlags[f.Name] = true
		}
	})
	argv := os.Args[1:]
	for i := 0; i < len(argv); i++ {
		a := argv[i]
		if strings.HasPrefix(a, "-") && len(a) > 1 && !isNumber(a) {
			flagArgs = append(flagArgs, a)
			name := strings.TrimLeft(strings.SplitN(a, "=", 2)[0], "-")
			if !strings.Contains(a, "=") && !boolFlags[name] && i+1 < len(argv) {
				flagArgs = append(flagArgs, argv[i+1])
				i++
			}
			continue
		}
		pos = append(pos, a)
	}
	_ = fs.Parse(flagArgs)
	if *showVersion {
		fmt.Println(version)
		return
	}
	if len(pos) == 0 {
		fs.Usage()
		os.Exit(2)
	}
	switch *onDialog {
	case "", "accept", "dismiss", "leave":
	default:
		fmt.Fprintln(os.Stderr, "--on-dialog must be accept, dismiss or leave")
		os.Exit(2)
	}
	cmd, rest := pos[0], pos[1:]
	if cmd == "doctor" { // read-only: never starts the orchestrator, a clone or Edge
		rep := hub.Doctor(hub.DoctorOptions{Channel: *channel, Endpoint: *endpoint, UserDataDir: *udd, Version: version})
		out(rep)
		if rep.Summary["fail"] > 0 {
			os.Exit(1)
		}
		return
	}
	opts := cdp.Options{Endpoint: *endpoint, UserDataDir: *udd, Channel: *channel}
	browser.MigrateLegacyState()
	spec, haveSpec := hub.FromOptions(opts)
	port, err := hub.ResolvePort(*portFlag) // EDGEAI_PORT overrides --port
	if err != nil {
		fail(err)
	}
	hopts := hub.Options{Idle: *idle, Size: *nodes, Port: port, Force: *force}

	switch cmd {
	case "serve":
		if *foreground { // one process of the group: standby, or master while it holds the lock
			n := &hub.Node{Idle: *idle, Version: version, Commit: buildCommit(), Size: *nodes, Port: port}
			if err := n.Run(); err != nil {
				fmt.Fprintln(os.Stderr, "Error:", err)
				os.Exit(1)
			}
			return
		}
		fmt.Fprintln(os.Stderr, "Starting the edgeai orchestrator group (3 processes: one master, two standbys)...")
		c, err := hub.Ensure(hopts)
		if err != nil {
			fail(err)
		}
		res := map[string]any{"orchestrator": "running", "pid": c.St.PID, "port": c.St.Port, "dir": hub.Dir()}
		if haveSpec { // serve --endpoint / --user-data-dir: bring that profile up too
			fmt.Fprintf(os.Stderr, "Opening %s... (if Edge asks to allow remote debugging, click Allow)\n", spec.Desc())
			if _, err := c.Open(spec, false); err != nil {
				res["profile"] = "not opened: " + err.Error()
			} else {
				res["profile"] = spec.Name
			}
		}
		out(res)
		return
	case "portal":
		c, err := hub.Ensure(hopts)
		if err != nil {
			fail(err)
		}
		u := c.St.PortalURL()
		if u == "" {
			fail(fmt.Errorf("the orchestrator (pid %d) has no portal; it is an older edgeai, run edgeai stop and edgeai portal again", c.St.PID))
		}
		if !*noOpen {
			if err := hub.OpenURL(u); err != nil {
				fmt.Fprintln(os.Stderr, "could not open a browser:", err)
			}
		}
		out(map[string]any{"portal": u, "note": "opens in your default browser; the link logs that browser in, keep it to yourself"})
		return
	case "profiles-migrate":
		steps, err := hub.PlanProfileMigration()
		if err != nil {
			fail(err)
		}
		if len(steps) == 0 {
			out(map[string]any{"migrate": "nothing to do", "to": hub.ProfilesDir()})
			return
		}
		if !*yes {
			out(map[string]any{"migrate": "preview", "to": hub.ProfilesDir(), "steps": steps,
				"note": "Edge is closed first for every folder marked running (its own close, never killed). Run again with --yes to do it."})
			return
		}
		if st, err := hub.Find(); err == nil { // the orchestrator may hold connections to these clones
			_ = hub.ClientFor(st).Stop()
		}
		steps, err = hub.MigrateProfiles(func(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a...) })
		res := map[string]any{"migrate": "done", "to": hub.ProfilesDir(), "steps": steps}
		if err != nil {
			res["migrate"] = "stopped"
			res["error"] = err.Error()
			out(res)
			os.Exit(1)
		}
		out(res)
		return
	case "stop":
		st, err := hub.Find()
		if err != nil {
			out(map[string]any{"session": "none running"})
			return
		}
		if err := hub.ClientFor(st).Stop(); err != nil {
			fail(err)
		}
		out(map[string]any{"session": "stopped", "pid": st.PID})
		return
	case "session":
		st, err := hub.Find()
		if err != nil {
			out(map[string]any{"session": "none running", "nodesAlive": hub.LiveNodes(), "start": "edgeai serve"})
			return
		}
		c := hub.ClientFor(st)
		h, _ := c.Health()
		h["session"] = "running"
		h["started"] = st.Started.Format(time.RFC3339)
		h["dir"] = hub.Dir()
		out(h)
		return
	}

	// Choose how to run: through the orchestrator (it owns the Edge connections and the profiles),
	// or directly with --no-session.
	var run cmds.Runner
	via := "direct connection"
	staleSession := ""
	if !*noSession {
		hopts.Idle = *idle
		if c, err := hub.Ensure(hopts); err == nil {
			c.Opts = hopts
			if haveSpec {
				c.Spec = &spec
			}
			if *hubProfile != "" {
				c.Profile = *hubProfile
			}
			run = c
			via = fmt.Sprintf("orchestrator pid %d", c.St.PID)
			if c.St.Version != version {
				staleSession = fmt.Sprintf("\nHint: the running orchestrator (pid %d) is edgeai %s, this is %s. Restart it to get new commands: "+
					"edgeai stop, then edgeai serve, or add --no-session.", c.St.PID, c.St.Version, version)
			}
		} else if cmd == "mcp" {
			mcp.Log("edgeai mcp: orchestrator unavailable (%v); connecting directly", err)
		} else {
			fail(err)
		}
	}
	if run == nil {
		def := "dismiss"
		if cmd == "mcp" {
			def = "leave" // the MCP connection persists
		}
		run = &cmds.Local{B: browser.New(opts), DefaultOnDialog: def, DefaultProfile: *profile, Isolate: cmd == "mcp" && os.Getenv("EDGEAI_SHARED_WINDOW") == ""}
	}
	defer run.Close()

	if cmd == "mcp" {
		mcp.Version = version
		mcp.MaxJobs, mcp.QueueTimeout = *jobs, *jobQueue
		mcp.Log("edgeai mcp: using %s", via)
		if err := mcp.Serve(run, os.Stdin, os.Stdout, *allowEval); err != nil {
			mcp.Log("mcp: %v", err)
			os.Exit(1)
		}
		return
	}

	req := cmds.Request{Cmd: cmd, Args: rest, Tab: *tab, Force: *force, Submit: *submit, Append: *appendText,
		Full: *full, Main: *mainOnly, Selector: *selector, Max: *maxChars, Limit: *limit, Chars: *chars, OnDialog: *onDialog,
		Account: *account, Since: *since, Pages: *pages, Kind: *kind, Chats: *nChats, JSON: *asJSON, Thread: *thread, Preserve: *preserveRead,
		AuthTimeout: *authTimeout, DownloadTimeout: *downloadTimeout,
		DownloadExtensions: downloadExtensions, DownloadPatterns: downloadPatterns,
		Profile: *profile, NewTab: *newTab, Folder: *folder, Unread: *unread, Report: *report, Email: *loginEmail, Index: pointIndex, Text: *pointText, VM: *vm, Reason: *reason, To: *moveTo, ToMailbox: *toMailbox, Yes: *yes, All: *all, Refresh: *refresh, Dax: *dax, Table: *tableOnly, Parent: *parent, Mailbox: *mailbox}
	switch cmd {
	case "eval":
		if *file != "" {
			src, err := os.ReadFile(*file)
			if err != nil {
				fail(err)
			}
			req.Args = []string{string(src)}
		}
	case "screenshot":
		req.Args = nil // the file path is local to this process
	case "close":
		if req.Tab == "" && len(rest) > 0 {
			req.Tab = rest[0]
		}
	}

	res, err := run.Run(req)
	if err != nil {
		run.Close()
		if staleSession != "" && strings.Contains(err.Error(), "unknown command") {
			err = fmt.Errorf("%w%s", err, staleSession)
		}
		fail(err)
	}
	switch v := res.(type) {
	case cmds.Image:
		file := "screenshot.png"
		if len(rest) > 0 {
			file = rest[0]
		}
		if err := os.WriteFile(file, v.PNG, 0o644); err != nil {
			fail(err)
		}
		out(map[string]any{"saved": file, "bytes": len(v.PNG)})
	case string:
		fmt.Println(v)
	default:
		if cmd == "status" {
			if m, ok := v.(map[string]any); ok {
				m["via"] = via
			}
		}
		out(v)
		if cmd == "eval" {
			if ok := evalOK(v); !ok {
				run.Close()
				os.Exit(1)
			}
		}
	}
}

// ------------------------------------------------------------ native host

// isNativeHost reports whether we were launched as a browser native-messaging
// host (the browser passes the extension origin) or asked to run as one.
func isNativeHost(args []string) bool {
	for _, a := range args {
		if a == "nativehost" ||
			strings.HasPrefix(a, "chrome-extension://") ||
			strings.HasPrefix(a, "moz-extension://") {
			return true
		}
	}
	return false
}

// nativeHostAllow is the set of commands the monitor extension may run. It is
// deny-by-default and deliberately excludes `eval` (code execution / data
// exfiltration) and `screenshot` (binary, often over the 1 MiB message cap),
// mirroring the trust boundary the MCP server applies to eval.
var nativeHostAllow = map[string]bool{
	"status": true, "tabs": true, "select": true, "open": true, "close": true,
	"goto": true, "back": true, "snapshot": true, "text": true, "query": true,
	"click": true, "type": true, "press": true, "scroll": true, "wait": true,
	"teams": true, "slack": true,
}

// nativeRequest is the JSON an extension sends per message.
type nativeRequest struct {
	Op       string   `json:"op"` // "health" | "run"
	Cmd      string   `json:"cmd"`
	Args     []string `json:"args"`
	Tab      string   `json:"tab"`
	Limit    int      `json:"limit"`
	Max      int      `json:"max"`
	Chars    int      `json:"chars"`
	Selector string   `json:"selector"`
	Submit   bool     `json:"submit"`
}

// runNativeHost reads framed JSON requests from stdin and writes framed JSON
// replies to stdout until the browser closes the port (EOF).
func runNativeHost() {
	in := bufio.NewReaderSize(os.Stdin, 1<<16)
	for {
		var req nativeRequest
		if err := nativemsg.Read(in, &req); err != nil {
			return // EOF or a framing error: end the host
		}
		resp := handleNative(req)
		if err := nativemsg.Write(os.Stdout, resp); err != nil {
			// The result was too big to send; reply with a small error instead
			// of leaving the extension waiting.
			_ = nativemsg.Write(os.Stdout, map[string]any{
				"ok": false, "error": "result too large for the extension; use a smaller limit"})
		}
	}
}

// handleNative connects to the running session fresh for each request, so the
// popup always reflects the current connection state.
func handleNative(req nativeRequest) map[string]any {
	st, err := hub.Find()
	if err != nil {
		return map[string]any{"ok": false, "connected": false, "error": err.Error()}
	}
	c := hub.ClientFor(st)
	if spec, ok := hub.FromOptions(cdp.Options{}); ok { // EDGE_USER_DATA_DIR etc. pick the profile
		c.Spec = &spec
	}
	switch req.Op {
	case "", "health":
		h, err := c.Health()
		if err != nil {
			return map[string]any{"ok": false, "connected": false, "error": err.Error()}
		}
		return map[string]any{"ok": true, "connected": true, "health": h}
	case "run":
		if !nativeHostAllow[req.Cmd] {
			return map[string]any{"ok": false, "connected": true,
				"error": "command '" + req.Cmd + "' is not available via the extension"}
		}
		r := cmds.Request{Cmd: req.Cmd, Args: req.Args, Tab: req.Tab, Limit: req.Limit,
			Max: req.Max, Chars: req.Chars, Selector: req.Selector, Submit: req.Submit}
		res, err := c.Run(r)
		if err != nil {
			return map[string]any{"ok": false, "connected": true, "error": err.Error()}
		}
		return map[string]any{"ok": true, "connected": true, "result": res}
	default:
		return map[string]any{"ok": false, "connected": true, "error": "unknown op: " + req.Op}
	}
}

// shortFlags maps each long flag to its one-letter form. -h is help (reserved).
var shortFlags = map[string]string{
	"tab": "t", "channel": "c", "user-data-dir": "d", "endpoint": "e", "allow-eval": "E",
	"no-session": "O", "foreground": "g", "idle": "I", "version": "v", "on-dialog": "D",
	"submit": "s", "append": "P", "full": "w", "force": "x", "main": "M", "max": "N", "file": "F",
	"limit": "L", "chars": "C", "selector": "q", "json": "j",
	"account": "W", "since": "S", "pages": "G", "kind": "k", "chats": "n", "thread": "H",
	"profile": "p", "new-tab": "T", "folder": "f", "unread": "u", "to": "o", "to-mailbox": "B",
	"yes": "y", "all": "a", "parent": "R", "mailbox": "m", "report": "r", "login-email": "l",
	"index": "i", "text": "X", "refresh": "Z", "dax": "A", "table": "Q",
}

func isNumber(s string) bool {
	_, err := fmt.Sscanf(s, "%g", new(float64))
	return err == nil
}

func evalOK(v any) bool {
	switch r := v.(type) {
	case *browser.EvalResult:
		return r.OK
	case map[string]any:
		ok, _ := r["ok"].(bool)
		return ok
	}
	return true
}

func out(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "Error:", err)
	os.Exit(1)
}
