//go:build darwin && cgo

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/logger"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/mac"
	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/lardan099/hyroute/frontend"
	"github.com/lardan099/hyroute/internal/release"
	"github.com/lardan099/hyroute/internal/uirpc"
	"github.com/lardan099/hyroute/internal/update"
)

// Bridge is bound to the page: window.go.main.Bridge (frontend/src/api.ts),
// as on Windows. Its calls go to the service over the socket.
type Bridge struct {
	peer    *uirpc.Peer
	app     string
	ctx     atomic.Pointer[context.Context]
	unsaved atomic.Int32
	closing atomic.Bool
	backup  backupTransfer
}

func (b *Bridge) Call(method string, args []json.RawMessage) (json.RawMessage, error) {
	r, err := b.peer.CallRaw(context.Background(), method, args)
	if errors.Is(err, uirpc.ErrClosed) {
		return nil, errors.New("нет связи со службой HyRoute")
	}
	return r, err
}

func (b *Bridge) SetUnsaved(n int) { b.unsaved.Store(int32(n)) }

func (b *Bridge) context() context.Context {
	if p := b.ctx.Load(); p != nil {
		return *p
	}
	return nil
}

// connectService connects to the service, installing it first (the
// administrator's password) when it is missing or of another version.
func connectService(app string) (*Bridge, error) {
	c, err := net.Dial("unix", sockPath)
	if err != nil {
		if _, ierr := os.Stat(servicePlist); ierr == nil {
			// Installed but not answering yet: just started, or restarting
			// after an update. It is given time before being installed
			// again over itself.
			c, err = waitService()
		}
	}
	if err != nil {
		c = nil
	}
	return windowSession(app, c, func() (net.Conn, error) {
		if err := asAdmin("--install-service"); err != nil {
			return nil, err
		}
		return waitService()
	}, updateSelf)
}

// An installer returning successfully does not prove which process
// answered. Verify the new connection and never prompt twice.
func windowSession(app string, c net.Conn, install func() (net.Conn, error), update func(string, string) error) (*Bridge, error) {
	installed := false
	for {
		if c == nil {
			var err error
			c, err = install()
			if err != nil {
				return nil, err
			}
			installed = true
		}
		b, v, err := serviceHello(app, c)
		if err != nil {
			c.Close()
			return nil, err
		}
		if v == version+" "+build {
			return b, nil
		}
		c.Close()
		svc, rev, ok := strings.Cut(v, " ")
		if _, err := release.Parse(svc); err != nil || !ok || strings.TrimSpace(rev) == "" {
			return nil, errors.New("служба HyRoute не сообщила версию и сборку")
		}
		if release.Compare(svc, version) > 0 {
			// Never replace a newer service with this app's older one.
			return nil, update(app, svc)
		}
		if installed {
			return nil, fmt.Errorf("после установки версия службы HyRoute (%s) не совпадает с приложением (%s %s). Откройте HyRoute снова", v, version, build)
		}
		c = nil
	}
}

// Set both handlers before Run starts reading. The service can send
// status events and calls while the window is still starting up.
func serviceHello(app string, c net.Conn) (*Bridge, string, error) {
	p := uirpc.New(c, c)
	b := &Bridge{app: app, peer: p}
	p.OnCall = b.answer
	var accepted atomic.Bool
	refused := make(chan string, 1)
	p.OnEvent = func(name string, args []json.RawMessage) {
		if name == "refused" && len(args) > 0 {
			var msg string
			json.Unmarshal(args[0], &msg)
			select {
			case refused <- msg:
			default:
			}
			return
		}
		if accepted.Load() {
			b.event(name, args)
		}
	}
	go p.Run()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	r, err := p.Call(ctx, "ServiceVersion")
	select {
	case msg := <-refused:
		return nil, "", errors.New(msg)
	default:
	}
	if err != nil {
		return nil, "", fmt.Errorf("служба HyRoute не отвечает: %w", err)
	}
	var v string
	if err := json.Unmarshal(r, &v); err != nil {
		return nil, "", fmt.Errorf("не удалось прочитать версию службы HyRoute: %w", err)
	}
	accepted.Store(v == version+" "+build)
	return b, v, nil
}

// ownApp is the HyRoute.app this window runs from.
func ownApp() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return ""
	}
	return filepath.Dir(filepath.Dir(filepath.Dir(exe)))
}

func replaceFromStage(app, svc string) error {
	if needsInstallation(app) {
		return errTemporaryApp
	}
	m, err := update.VerifyApp(appStageDir)
	if err != nil {
		return err
	}
	if release.Compare(m.Version, svc) != 0 {
		return fmt.Errorf("копия HyRoute.app службы версии %s", m.Version)
	}
	return replaceBundle(filepath.Join(appStageDir, update.AppBundle), app)
}

// updateSelf replaces this app with the service's copy of version svc
// (appStageDir) and opens it; it returns only when that failed.
func updateSelf(app, svc string) error {
	err := replaceFromStage(app, svc)
	if err == nil {
		if err := reopen(app); err != nil {
			return err
		}
		os.Exit(0)
	}
	return appNotUpdated(svc, err)
}

func appNotUpdated(svc string, err error) error {
	return fmt.Errorf("служба HyRoute обновлена до %s, а это приложение — версия %s, и заменить его не получилось (%v). "+
		"Скачайте HyRoute %s: https://github.com/%s/releases/latest — и замените им HyRoute.app в «Программах». Настройки сохранятся.",
		svc, version, err, svc, updateRepo)
}

// Allow the service to restart, then wait for the old window to exit.
// Otherwise open may just activate the instance that is quitting.
const reopenScript = `
sleep 4
while kill -0 "$1" 2>/dev/null; do sleep 0.2; done
exec "$2" "$0"
`

func reopen(app string) error {
	cmd := exec.Command("/bin/sh", "-c", reopenScript, app, fmt.Sprint(os.Getpid()), "/usr/bin/open")
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("HyRoute обновлён. Откройте приложение вручную: %w", err)
	}
	return cmd.Process.Release()
}

func waitService() (net.Conn, error) {
	deadline := time.Now().Add(15 * time.Second)
	for {
		c, err := net.Dial("unix", sockPath)
		if err == nil {
			return c, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("служба HyRoute не запустилась (журнал: %s): %w", serviceLog, err)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func alert(text string) {
	script := `display alert "HyRoute" message "` + strings.ReplaceAll(strings.ReplaceAll(text, `\`, `\\`), `"`, `\"`) + `" as critical`
	exec.Command("/usr/bin/osascript", "-e", script).Run()
}

// runWindow is HyRoute.app: the window of the service.
func runWindow() {
	app, relaunch, err := prepareWindowApp(ownApp(), installedApp, version, confirmInstall)
	if errors.Is(err, errInstallCancelled) {
		return
	}
	if err != nil {
		alert(err.Error())
		os.Exit(1)
	}
	if relaunch {
		if err := reopen(app); err != nil {
			alert(err.Error())
		}
		return
	}
	b, err := connectService(app)
	if err != nil {
		alert(err.Error())
		os.Exit(1)
	}
	go startMenubar()
	peer := b.peer
	// The service updates this app: it is told where it runs from.
	if app != "" {
		peer.Notify("client.app", app)
	}
	go func() {
		<-peer.Done()
		// The service is gone (stopped, restarted by launchd).
		if b.closing.Load() {
			return
		}
		alert("Связь со службой HyRoute потеряна. Откройте HyRoute снова.")
		if ctx := b.context(); ctx != nil {
			runtime.Quit(ctx)
		}
		time.Sleep(3 * time.Second)
		os.Exit(0)
	}()
	err = wails.Run(&options.App{
		Title:            "HyRoute",
		Width:            1180,
		Height:           760,
		MinWidth:         900,
		MinHeight:        560,
		BackgroundColour: &options.RGBA{R: 24, G: 26, B: 31, A: 255},
		AssetServer:      &assetserver.Options{Assets: frontend.Dist},
		LogLevel:         logger.ERROR,
		OnStartup: func(ctx context.Context) {
			b.ctx.Store(&ctx)
			// An update may have arrived before Wails created the window.
			if b.closing.Load() {
				runtime.Quit(ctx)
			}
		},
		OnDomReady: func(ctx context.Context) {
			peer.Notify("window.ready")
		},
		OnBeforeClose: func(ctx context.Context) bool {
			if n := b.unsaved.Load(); n > 0 && !b.closing.Load() {
				r, _ := runtime.MessageDialog(ctx, runtime.MessageDialogOptions{
					Type: runtime.QuestionDialog, Title: "HyRoute",
					Message:       "Есть несохранённые изменения. Закрыть окно и потерять их?",
					Buttons:       []string{"Закрыть", "Отмена"},
					DefaultButton: "Отмена",
				})
				if r != "Закрыть" && r != "Yes" {
					return true
				}
			}
			b.closing.Store(true)
			return false
		},
		Bind: []any{b},
		Mac: &mac.Options{
			Appearance: mac.DefaultAppearance,
			About:      &mac.AboutInfo{Title: "HyRoute", Message: version},
		},
	})
	if err != nil {
		alert(err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}

func (b *Bridge) event(name string, args []json.RawMessage) {
	if name == "service.updated" {
		// Only reopen the installed copy this window registered.
		var target string
		if len(args) > 0 {
			json.Unmarshal(args[0], &target)
		}
		b.closing.Store(true)
		if b.app != "" && b.app == target {
			if err := reopen(b.app); err != nil {
				alert(err.Error())
			}
		}
		if ctx := b.context(); ctx != nil {
			runtime.Quit(ctx)
		}
		return
	}
	ctx := b.context()
	if ctx == nil {
		return
	}
	data := make([]any, len(args))
	for i, a := range args {
		json.Unmarshal(a, &data[i])
	}
	runtime.EventsEmit(ctx, name, data...)
}

// answer serves the service's calls: what needs the window or the user's
// session.
func (b *Bridge) answer(method string, args []json.RawMessage) (any, error) {
	ctx := b.context()
	if ctx == nil {
		return nil, errors.New("окно ещё открывается")
	}
	arg := func(i int, v any) error {
		if i >= len(args) {
			return fmt.Errorf("%s: нет аргумента %d", method, i+1)
		}
		return json.Unmarshal(args[i], v)
	}
	switch method {
	case "app.replace":
		var target, ver string
		if err := arg(0, &target); err != nil {
			return nil, err
		}
		if err := arg(1, &ver); err != nil {
			return nil, err
		}
		if target == "" || target != b.app || release.Compare(ver, version) <= 0 {
			return nil, errors.New("окно или версия HyRoute изменились, повторите обновление")
		}
		return nil, replaceFromStage(b.app, ver)
	case "show":
		runtime.WindowShow(ctx)
		return nil, nil
	case "close":
		b.closing.Store(true)
		runtime.Quit(ctx)
		return nil, nil
	case "clipboard.get":
		return runtime.ClipboardGetText(ctx)
	case "clipboard.set":
		var s string
		if err := arg(0, &s); err != nil {
			return nil, err
		}
		return nil, runtime.ClipboardSetText(ctx, s)
	case "dialog.open":
		var o runtime.OpenDialogOptions
		if err := arg(0, &o); err != nil {
			return nil, err
		}
		return runtime.OpenFileDialog(ctx, o)
	case "dialog.openBackup", "dialog.backupNext":
		return b.backup.answer(ctx, method, args, runtime.OpenFileDialog)
	case "dialog.save":
		var o runtime.SaveDialogOptions
		if err := arg(0, &o); err != nil {
			return nil, err
		}
		return runtime.SaveFileDialog(ctx, o)
	case "reveal", "open.extension":
		// The browser extension's folder, in Finder.
		return nil, showBrowserFolder(method == "reveal")
	case "open.browser":
		var app, page string
		if err := arg(0, &app); err != nil {
			return nil, err
		}
		if err := arg(1, &page); err != nil {
			return nil, err
		}
		if !strings.HasPrefix(app, "/Applications/") || !strings.HasSuffix(app, ".app") || !strings.HasSuffix(page, "://extensions/") {
			return nil, errors.New("открывается только страница расширений браузера")
		}
		return nil, exec.Command("/usr/bin/open", "-a", app, page).Run()
	case "open":
		var s string
		if err := arg(0, &s); err != nil {
			return nil, err
		}
		if !strings.HasPrefix(s, "https://") && !strings.HasPrefix(s, "http://") {
			return nil, errors.New("открываются только ссылки http и https")
		}
		runtime.BrowserOpenURL(ctx, s)
		return nil, nil
	}
	return nil, fmt.Errorf("окно не знает вызова %q", method)
}
