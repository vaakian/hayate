package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Installed is where the command went.
type Installed struct {
	Link   string // the symlink made
	OnPath bool   // its folder is on $PATH
}

// Install links the hayate command to this binary, in dir, or else the
// first folder on path it can write of /opt/homebrew/bin, /usr/local/bin
// and ~/.local/bin, or else ~/.local/bin.
func Install(dir string, path []string) (Installed, error) {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return Installed{}, err
	}
	home, _ := os.UserHomeDir()
	local := filepath.Join(home, ".local", "bin")
	if dir == "" {
		dir = local
		for _, d := range []string{"/opt/homebrew/bin", "/usr/local/bin", local} {
			if slices.Contains(path, d) && writable(d) {
				dir = d
				break
			}
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Installed{}, err
	}
	link := filepath.Join(dir, "hayate")
	if fi, err := os.Lstat(link); err == nil {
		if fi.Mode()&os.ModeSymlink == 0 {
			return Installed{}, fmt.Errorf("%s exists and is not a link; remove it first", link)
		}
		if err := os.Remove(link); err != nil {
			return Installed{}, err
		}
	}
	if err := os.Symlink(exe, link); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return Installed{}, fmt.Errorf("can't write %s: try hayate install ~/.local/bin", dir)
		}
		return Installed{}, err
	}
	return Installed{Link: link, OnPath: slices.Contains(path, dir)}, nil
}

// ShellPATH is the PATH of the user's login shell: an app started from the
// Finder has only the system's.
func ShellPATH() []string {
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/zsh"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, shell, "-l", "-i", "-c", `printf '\n%s' "$PATH"`).Output()
	if err != nil && len(out) == 0 {
		return filepath.SplitList(os.Getenv("PATH"))
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	return filepath.SplitList(lines[len(lines)-1])
}

func writable(dir string) bool {
	f, err := os.CreateTemp(dir, ".hayate-check-*")
	if err != nil {
		return false
	}
	f.Close()
	os.Remove(f.Name())
	return true
}

func cmdInstall(c *ctx, args []string) int {
	pos, err := parse(c.flags(), args)
	if err != nil {
		return c.fail(err)
	}
	dir := ""
	if len(pos) > 0 {
		if dir, err = absPath(pos[0]); err != nil {
			return c.fail(err)
		}
	}
	in, err := Install(dir, filepath.SplitList(os.Getenv("PATH")))
	if err != nil {
		return c.fail(err)
	}
	c.out("Linked %s\n", in.Link)
	if !in.OnPath {
		shell := filepath.Base(os.Getenv("SHELL"))
		rc := "~/.zshrc"
		if strings.Contains(shell, "bash") {
			rc = "~/.bash_profile"
		}
		c.out("%s is not on your PATH. Add it:\n  echo 'export PATH=\"%s:$PATH\"' >> %s\n", filepath.Dir(in.Link), filepath.Dir(in.Link), rc)
	}
	return ExitOK
}
