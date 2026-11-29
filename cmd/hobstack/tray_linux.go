//go:build linux

package main

import (
	_ "embed"
	"fmt"
	"os"
	"sync"
	"time"

	"fyne.io/systray"
)

// The icon next to the clock on Linux: StatusNotifierItem over DBus (fyne.io/systray, pure Go). Works in KDE, XFCE,
// Cinnamon, MATE and in GNOME with the AppIndicator extension; without a watcher HobStack keeps running, without the icon.
// Click = opens HobStack; the menu has Open HobStack / Quit HobStack. No native dialog: with agents
// working, the first Quit changes the text ("click again to quit"), the second (within 10 s) stops.

//go:embed trayicon.png
var trayIcon []byte

type tray struct {
	end  func()
	once sync.Once
}

func startTray(open, quit func(), active func() int) *tray {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return nil // server without a desktop
	}
	onReady := func() {
		systray.SetIcon(trayIcon)
		systray.SetTitle("HobStack")
		systray.SetTooltip("HobStack")
		systray.SetOnTapped(func() { go open() })
		mOpen := systray.AddMenuItem("Open HobStack", "")
		systray.AddSeparator()
		mQuit := systray.AddMenuItem("Quit HobStack", "")
		go func() {
			var armed time.Time // when the confirmation was requested
			for {
				select {
				case <-mOpen.ClickedCh:
					go open()
				case <-mQuit.ClickedCh:
					if n := active(); n > 0 && time.Since(armed) > 10*time.Second {
						armed = time.Now()
						mQuit.SetTitle(fmt.Sprintf("%d agent(s) working: click again to quit", n))
						go func() {
							time.Sleep(10 * time.Second)
							mQuit.SetTitle("Quit HobStack")
						}()
						continue
					}
					go quit()
				}
			}
		}()
	}
	start, end := systray.RunWithExternalLoop(onReady, func() {})
	start()
	return &tray{end: end}
}

// Close removes the icon (on shutdown and before the restart after an update).
func (t *tray) Close() {
	if t == nil {
		return
	}
	t.once.Do(func() {
		defer func() { recover() }() // without DBus, systray has no connection to close
		t.end()
	})
}

func menuBarAvailable() bool { return false }

func runMenuBar() {}

func stopMenuBar() {}
