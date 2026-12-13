// Hayate is a download manager for macOS — web downloads over many
// connections and BitTorrent — that finds the fastest way out of whatever
// network the Mac is on: around a VPN's TUN device when servers and peers
// are faster directly, through it when they're not, through a proxy when
// nothing else gets out. Its interface is native UI drawn by MyGo.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/vaakian/hayate/internal/cli"
	"github.com/vaakian/hayate/internal/control"
	"github.com/vaakian/hayate/internal/engine"
	msg "github.com/vaakian/hayate/locales"
)

func main() {
	app := mygo.App
	app.SetName("Hayate")

	// hayate add …, hayate mcp: the command line, not the app.
	version := app.Version()
	if version == "" {
		version = "dev"
	}
	if code, ok := cli.Dispatch(os.Args[1:], cli.DefaultEnv(version, true)); ok {
		os.Exit(code)
	}

	dataDir, err := app.Path(mygo.PathUserData)
	if err != nil {
		log.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	store, err := engine.OpenStore(dataDir, engine.DefaultSettings(filepath.Join(home, "Downloads")))
	if errors.Is(err, engine.ErrLocked) {
		log.Fatal("Hayate is running already")
	}
	if err != nil {
		log.Fatal(err)
	}
	logf, _ := os.OpenFile(filepath.Join(dataDir, "hayate.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	eng := engine.New(store, logf)
	a := newApp(eng)

	// Launched for the command line or an agent: the menu bar only, until a
	// window is asked for.
	background := slices.Contains(os.Args[1:], "--background")
	if background {
		app.SetActivationPolicy(mygo.ActivationPolicyAccessory)
	}

	var win *mygo.Window
	var tray *mygo.Tray
	var ctl *control.Server
	openWindow := func() {
		if background {
			background = false
			app.SetActivationPolicy(mygo.ActivationPolicyRegular)
		}
		if win != nil {
			win.Show()
			win.Focus()
			return
		}
		win = mygo.NewWindow(mygo.WindowOptions{
			Title:     "Hayate",
			Width:     1080,
			Height:    720,
			MinWidth:  760,
			MinHeight: 480,
			StateKey:  "main",
			// The toolbar of each page is the title bar, the window's
			// controls centered in its height (minBar).
			TitleBarStyle:        mygo.TitleBarHidden,
			TrafficLightPosition: &mygo.Point{X: 20, Y: 20},
			Content:              ui.View(a.view),
		})
		win.OnClosed(func() { win = nil })
	}
	// Magnet links, .torrent files and pasted text reach the window.
	deliver := func(text string) {
		openWindow()
		win.Update(func() { a.addInput(text) })
	}

	a.notify = func(title, body string) {
		go mygo.NewNotification(mygo.NotificationOptions{Title: title, Body: body}).Show()
	}
	a.reveal = func(p string) {
		if p != "" {
			mygo.Shell.ShowItemInFolder(p)
		}
	}
	a.open = func(p string) {
		if p != "" {
			mygo.Shell.OpenPath(p)
		}
	}
	a.openURL = func(u string) { mygo.Shell.OpenExternal(u) }
	a.chooseFile = func() []string {
		files, _ := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent:   win,
			Title:    msg.ChooseTorrent(),
			Multiple: true,
			Filters:  []mygo.FileFilter{{Name: "BitTorrent", Extensions: []string{"torrent"}}},
		})
		return files
	}
	a.chooseDir = func(cur string) string {
		dirs, _ := mygo.Dialog.Open(mygo.OpenDialogOptions{
			Parent: win, Title: msg.DownloadFolder(), DefaultPath: cur, Directory: true, CreateDirectories: true,
		})
		if len(dirs) == 0 {
			return ""
		}
		return dirs[0]
	}
	// Keep the Mac awake while something downloads, if the setting says.
	var release func()
	a.onTotals = func(down, up float64, active int) {
		if tray != nil {
			tray.SetTitle("↓" + pad(trayRate(down)) + " ↑" + pad(trayRate(up)))
		}
		app.SetBadgeCount(active)
		awake := active > 0 && eng.Settings().KeepAwake
		switch {
		case awake && release == nil:
			release = mygo.Power.KeepAwake(msg.AwakeReason(), false)
		case !awake && release != nil:
			release()
			release = nil
		}
	}

	app.OnOpenURL(func(u string) { deliver(u) })
	app.OnOpenFile(func(p string) { deliver(p) })
	app.SetOpenFileExtensions("torrent")

	app.WhenReady(func() {
		if err := eng.Start(); err != nil {
			mygo.Dialog.Error("Hayate", err.Error())
		}
		// The command line and agents talk to the engine through here.
		ctl, err = control.Serve(control.DefaultSocket(), eng, version)
		if err != nil {
			fmt.Fprintf(logf, "%s control: %v\n", time.Now().Format(time.RFC3339), err)
		}
		app.SetMenu(menu(a, openWindow))
		mygo.Network.OnChanged(func(mygo.NetworkStatus) { eng.Nudge() })
		// After sleep the network may be another: look again.
		mygo.Power.OnResume(eng.Reprobe)
		tray, _ = mygo.NewTray(mygo.TrayOptions{
			ID:              "speed",
			Icon:            trayIcon(),
			IconIsTemplate:  true,
			MonospacedTitle: true,
			Title:           "↓   0K ↑   0K",
			Menu:            trayMenu(a, openWindow),
		})
		if !background {
			openWindow()
		}
	})
	app.OnWillQuit(func(*mygo.QuitEvent) {
		if release != nil {
			release()
		}
		if ctl != nil {
			ctl.Close()
		}
		eng.Close()
	})
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}

// pad right-aligns a rate in five figure spaces, so the title keeps its
// width.
func pad(s string) string {
	for len([]rune(s)) < 5 {
		s = " " + s
	}
	return s
}

// do runs fn on the window's thread, opening it first.
func do(a *app, open func(), fn func()) func(*mygo.MenuItem, *mygo.Window) {
	return func(_ *mygo.MenuItem, w *mygo.Window) {
		open()
		if a.c != nil {
			a.c.Post(fn)
		}
	}
}

func menu(a *app, open func()) *mygo.Menu {
	return mygo.NewMenu([]*mygo.MenuItem{
		{Label: "Hayate", Submenu: []*mygo.MenuItem{
			{Role: mygo.RoleAbout},
			mygo.Separator(),
			{Label: msg.Settings(), Accelerator: "CmdOrCtrl+,", Click: do(a, open, func() { a.prefs.Set(true) })},
			mygo.Separator(),
			{Role: mygo.RoleServices},
			mygo.Separator(),
			{Role: mygo.RoleHide},
			{Role: mygo.RoleHideOthers},
			{Role: mygo.RoleUnhide},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}},
		{Label: msg.MenuFile(), Submenu: []*mygo.MenuItem{
			{Label: msg.AddTorrent(), Accelerator: "CmdOrCtrl+N", Click: do(a, open, a.openAdd)},
			{Label: msg.ChooseTorrent(), Accelerator: "CmdOrCtrl+O", Click: do(a, open, func() { a.addFiles(a.chooseFile()) })},
			mygo.Separator(),
			{Label: msg.PauseAll(), Click: do(a, open, func() { a.setAllPaused(true) })},
			{Label: msg.ResumeAll(), Click: do(a, open, func() { a.setAllPaused(false) })},
			mygo.Separator(),
			{Role: mygo.RoleClose},
		}},
		{Role: mygo.RoleEditMenu},
		{Label: msg.MenuView(), Submenu: []*mygo.MenuItem{
			{Label: msg.PageAll(), Accelerator: "CmdOrCtrl+1", Click: do(a, open, func() { a.page.Set(pageAll) })},
			{Label: msg.PageSearch(), Accelerator: "CmdOrCtrl+2", Click: do(a, open, func() { a.page.Set(pageSearch) })},
			{Label: msg.PageNetwork(), Accelerator: "CmdOrCtrl+3", Click: do(a, open, func() { a.page.Set(pageNetwork) })},
			mygo.Separator(),
			{Label: msg.Reprobe(), Accelerator: "CmdOrCtrl+R", Click: do(a, open, func() { a.eng.Reprobe(); a.poke() })},
		}},
		{Role: mygo.RoleWindowMenu},
	})
}

func trayMenu(a *app, open func()) *mygo.Menu {
	return mygo.NewMenu([]*mygo.MenuItem{
		{Label: msg.ShowHayate(), Click: func(*mygo.MenuItem, *mygo.Window) { open() }},
		{Label: msg.AddTorrent(), Click: do(a, open, a.openAdd)},
		mygo.Separator(),
		{Label: msg.PauseAll(), Click: do(a, open, func() { a.setAllPaused(true) })},
		{Label: msg.ResumeAll(), Click: do(a, open, func() { a.setAllPaused(false) })},
		mygo.Separator(),
		{Label: msg.Quit(), Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() }},
	})
}

// trayIcon draws the menu bar's icon: a down arrow over a bar, black on
// transparent for macOS to tint, 32×32 for Retina.
func trayIcon() []byte {
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	ink := color.NRGBA{0, 0, 0, 255}
	for y := 4; y < 20; y++ {
		for x := 14; x < 18; x++ {
			img.Set(x, y, ink)
		}
	}
	for i := 0; i < 9; i++ {
		for x := 7 + i; x < 25-i; x++ {
			img.Set(x, 16+i, ink)
		}
	}
	for y := 27; y < 30; y++ {
		for x := 6; x < 26; x++ {
			img.Set(x, y, ink)
		}
	}
	var b bytes.Buffer
	png.Encode(&b, img)
	return b.Bytes()
}
