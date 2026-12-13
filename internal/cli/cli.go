// Package cli is Hayate's command line. It drives the running app
// through its control socket, starting the app in the menu bar when a
// command needs it. Output is English; --json gives the API's own form.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/vaakian/hayate/internal/control"
)

// Exit codes.
const (
	ExitOK         = 0
	ExitFailed     = 1 // a download failed, or the app refused
	ExitUsage      = 2
	ExitNotRunning = 3 // no app answered
	ExitNotFound   = 4 // no such download, or an ambiguous prefix
	ExitTimeout    = 5
	ExitDetached   = 130 // interrupted while waiting; downloads go on
)

// Env is the world a command runs in; tests give their own.
type Env struct {
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Socket         string
	// Version is this program's.
	Version string
	// SelfIsApp says this binary is the app's own, which it can start;
	// otherwise the app is started by its bundle ID.
	SelfIsApp bool
	// Launch starts the app in the background; nil uses the default.
	Launch func() error
	// TTY says Stderr is a terminal, for live progress.
	TTY bool
	// Interactive says Stdin is a terminal, for questions.
	Interactive bool
}

// DefaultEnv is the process's.
func DefaultEnv(version string, selfIsApp bool) Env {
	return Env{
		Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr, Socket: control.DefaultSocket(),
		Version: version, SelfIsApp: selfIsApp, TTY: isTerminal(os.Stderr), Interactive: isTerminal(os.Stdin),
	}
}

func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// command is a subcommand.
type command struct {
	name, args, help string
	// launch: start the app when it isn't running.
	launch bool
	run    func(c *ctx, args []string) int
}

var commands []command

func init() {
	commands = []command{
		{"add", "[flags] <link|magnet|file.torrent|->...", "Add downloads and print their IDs (- reads links from stdin)", true, cmdAdd},
		{"get", "[flags] <link|magnet|file.torrent>...", "Download, show progress, and print the finished paths", true, cmdGet},
		{"ls", "[-s status] [-q] [--json]", "List downloads", false, cmdList},
		{"info", "<id> [--json]", "Show a download: options, files, peers, routes", false, cmdInfo},
		{"wait", "[-t timeout] <id>...", "Wait for downloads to finish", false, cmdWait},
		{"pause", "<id>...|all", "Pause downloads", false, cmdPause},
		{"resume", "<id>...|all", "Resume downloads, failed ones too", false, cmdResume},
		{"rm", "[--delete] [-y] <id>...", "Remove downloads, and their files with --delete", false, cmdRemove},
		{"set", "<id> [-c n] [-l rate] [--sequential[=false]] [--seed s]", "Change a download's options", false, cmdSet},
		{"files", "<id> [--only list] [--want list] [--skip list]", "List or choose a torrent's files (list: 0,2,5-9)", false, cmdFiles},
		{"open", "<id>", "Open a finished download", false, cmdOpen},
		{"reveal", "<id>", "Show a download in Finder", false, cmdReveal},
		{"limit", "[down [up]]", "Show or set the speed limits (500K, 5M, 0 for none)", false, cmdLimit},
		{"search", "[-n count] [--add list] <query>", "Search torrents in the app's sources", true, cmdSearch},
		{"status", "[--json]", "Speeds, counts and the route in use", false, cmdStatus},
		{"net", "[--json]", "The network: environment, route, probe results", false, cmdNet},
		{"reprobe", "", "Probe the network again", false, cmdReprobe},
		{"settings", "[key=value...] [--json]", "Show or change settings", false, cmdSettings},
		{"mcp", "", "Serve the Model Context Protocol on stdio, for AI agents", true, cmdMCP},
		{"install", "[dir]", "Put the hayate command on your PATH", false, cmdInstall},
		{"version", "", "Print the version", false, cmdVersion},
		{"help", "[command]", "Show help", false, cmdHelp},
	}
}

func find(name string) *command {
	for i := range commands {
		if commands[i].name == name {
			return &commands[i]
		}
	}
	return nil
}

// Dispatch runs args as a command when they are one, and tells whether
// they were. The app's binary calls it first: a bare launch, a path or a
// URL is the app's; a word it doesn't know is a mistake, not a reason to
// open a window.
func Dispatch(args []string, env Env) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	a := args[0]
	switch a {
	case "-h", "--help":
		return cmdHelp(newCtx(env, false), nil), true
	case "-v", "--version":
		return cmdVersion(newCtx(env, false), nil), true
	}
	if strings.HasPrefix(a, "-") || strings.ContainsAny(a, "/:.") {
		return 0, false
	}
	return Main(args, env), true
}

// Main runs a command line, args without the program's name.
func Main(args []string, env Env) int {
	if len(args) == 0 {
		return cmdHelp(newCtx(env, false), nil)
	}
	cmd := find(args[0])
	if cmd == nil {
		fmt.Fprintf(env.Stderr, "hayate: unknown command %q; see hayate help\n", args[0])
		return ExitUsage
	}
	c := newCtx(env, cmd.launch)
	c.cmd = cmd
	return cmd.run(c, args[1:])
}

// ctx is a running command.
type ctx struct {
	env    Env
	cmd    *command
	cl     *control.Client
	launch bool
	ctx    context.Context
}

func newCtx(env Env, launch bool) *ctx {
	if env.Socket == "" {
		env.Socket = control.DefaultSocket()
	}
	if os.Getenv("HAYATE_NO_LAUNCH") != "" {
		launch = false
	}
	return &ctx{env: env, cl: control.NewClient(env.Socket), launch: launch, ctx: context.Background()}
}

func (c *ctx) out(format string, args ...any) { fmt.Fprintf(c.env.Stdout, format, args...) }
func (c *ctx) errf(format string, args ...any) {
	fmt.Fprintf(c.env.Stderr, "hayate: "+format+"\n", args...)
}

// flags makes a command's flag set.
func (c *ctx) flags() *flag.FlagSet {
	fs := flag.NewFlagSet("hayate "+c.cmd.name, flag.ContinueOnError)
	fs.SetOutput(c.env.Stderr)
	fs.Usage = func() {
		fmt.Fprintf(c.env.Stderr, "usage: hayate %s %s\n\n%s.\n", c.cmd.name, c.cmd.args, c.cmd.help)
		n := 0
		fs.VisitAll(func(*flag.Flag) { n++ })
		if n > 0 {
			fmt.Fprintln(c.env.Stderr, "\nflags:")
			fs.PrintDefaults()
		}
	}
	return fs
}

// parse parses flags anywhere among the arguments, as people type them:
// hayate add URL -d ~/ISOs.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		args = fs.Args()
		if len(args) == 0 {
			return pos, nil
		}
		if args[0] == "--" {
			return append(pos, args[1:]...), nil
		}
		pos = append(pos, args[0])
		args = args[1:]
	}
}

// fail reports err and picks the exit code.
func (c *ctx) fail(err error) int {
	switch {
	case errors.Is(err, flag.ErrHelp):
		return ExitOK
	case errors.Is(err, control.ErrNotRunning):
		c.errf("Hayate is not running. Open it, or run a command that starts it (hayate add …)")
		return ExitNotRunning
	case control.NotFound(err):
		c.errf("%v", err)
		return ExitNotFound
	}
	c.errf("%v", err)
	return ExitFailed
}

// usage reports a mistake in the command line.
func (c *ctx) usage(format string, args ...any) int {
	c.errf(format, args...)
	fmt.Fprintf(c.env.Stderr, "usage: hayate %s %s\n", c.cmd.name, c.cmd.args)
	return ExitUsage
}

// ready makes sure the app answers, starting it if the command may.
func (c *ctx) ready() error {
	_, err := c.cl.Status(c.ctx)
	if !errors.Is(err, control.ErrNotRunning) || !c.launch {
		return err
	}
	if c.env.TTY {
		fmt.Fprintln(c.env.Stderr, "Starting Hayate…")
	}
	launch := c.env.Launch
	if launch == nil {
		launch = func() error { return Launch(c.env.SelfIsApp) }
	}
	if err := launch(); err != nil {
		return fmt.Errorf("starting Hayate: %w", err)
	}
	return c.cl.Wait(c.ctx, 20*time.Second)
}

// BundleID is the app's.
const BundleID = "dev.vaakian.hayate"

// Launch starts the app in the menu bar. The app's own binary starts its
// bundle, or itself when it has none (a development build); another
// binary asks Launch Services for the bundle ID.
func Launch(selfIsApp bool) error {
	if selfIsApp {
		exe, err := os.Executable()
		if err == nil {
			exe, err = filepath.EvalSymlinks(exe)
		}
		if err != nil {
			return err
		}
		if i := strings.Index(exe, ".app/Contents/MacOS/"); i > 0 {
			return exec.Command("open", "-g", "-a", exe[:i+len(".app")], "--args", "--background").Run()
		}
		cmd := exec.Command(exe, "--background")
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		return cmd.Start()
	}
	out, err := exec.Command("open", "-g", "-b", BundleID, "--args", "--background").CombinedOutput()
	if err != nil {
		return fmt.Errorf("%v: %s (is Hayate in Applications?)", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// interrupt is a context that ends on Ctrl-C.
func (c *ctx) interrupt() (context.Context, func()) {
	return signal.NotifyContext(c.ctx, os.Interrupt, syscall.SIGTERM)
}

// printJSON writes v indented.
func (c *ctx) printJSON(v any) int {
	enc := json.NewEncoder(c.env.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return c.fail(err)
	}
	return ExitOK
}

func cmdHelp(c *ctx, args []string) int {
	if len(args) > 0 {
		if cmd := find(args[0]); cmd != nil {
			c.cmd = cmd
			cmd.run(c, []string{"-h"})
			return ExitOK
		}
	}
	w := c.env.Stdout
	fmt.Fprintf(w, "Hayate %s — downloads over many connections and BitTorrent, on the fastest route.\n\n", c.env.Version)
	fmt.Fprintln(w, "usage: hayate <command> [arguments]")
	fmt.Fprintln(w)
	width := 0
	for _, cmd := range commands {
		width = max(width, len(cmd.name))
	}
	for _, cmd := range commands {
		fmt.Fprintf(w, "  %-*s  %s\n", width, cmd.name, cmd.help)
	}
	fmt.Fprintln(w, `
IDs may be shortened to any unique prefix. Read commands take --json.
"hayate help <command>" shows a command's flags.

Exit codes: 0 ok, 1 failed, 2 usage, 3 Hayate not running, 4 no such
download, 5 timed out, 130 interrupted (downloads go on in the app).

Environment: HAYATE_SOCKET (the app's socket), HAYATE_NO_LAUNCH=1 (never
start the app).`)
	return ExitOK
}

func cmdVersion(c *ctx, args []string) int {
	c.out("hayate %s\n", c.env.Version)
	if st, err := c.cl.Status(c.ctx); err == nil && st.Version != c.env.Version {
		c.out("app %s\n", st.Version)
	}
	return ExitOK
}

// absPath makes p absolute against the working directory, expanding ~.
func absPath(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		p = filepath.Join(home, p[1:])
	}
	return filepath.Abs(p)
}

// isLink tells links from paths.
func isLink(s string) bool {
	l := strings.ToLower(s)
	return slices.ContainsFunc([]string{"http://", "https://", "magnet:", "hayate:", "file://"}, func(p string) bool {
		return strings.HasPrefix(l, p)
	})
}
