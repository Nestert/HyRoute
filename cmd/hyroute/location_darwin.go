package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/lardan099/hyroute/internal/release"
	"github.com/lardan099/hyroute/internal/update"
)

const installedApp = "/Applications/HyRoute.app"

var errTemporaryApp = errors.New("эта копия HyRoute открыта из временной папки или с диска только для чтения. Установите HyRoute.app в «Программы»")
var errInstallCancelled = errors.New("установка HyRoute отменена")

// Check the actual mount. The name of the temporary directory is only
// an extra hint. Never try to reconstruct a pre-translocation path.
func needsInstallation(app string) bool {
	if app == "" {
		return false
	}
	if strings.Contains(filepath.Clean(app), "/AppTranslocation/") || filepath.Dir(app) == appStageDir {
		return true
	}
	if strings.HasSuffix(app, ".app") && filepath.Base(app) != update.AppBundle {
		return true // Finder may have named the download "HyRoute 2.app".
	}
	if home, err := os.UserHomeDir(); err == nil && strings.HasPrefix(app, filepath.Join(home, "Downloads")+"/") {
		return true
	}
	var fs unix.Statfs_t
	return unix.Statfs(app, &fs) == nil && fs.Flags&unix.MNT_RDONLY != 0
}

// installedVersion refuses symlinks, incomplete bundles and unrelated
// applications even if they happen to have the expected filename.
func installedVersion(app string) (string, error) {
	fi, err := os.Lstat(app)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if !fi.IsDir() || filepath.Base(app) != update.AppBundle {
		return "", errors.New("путь установки занят другим файлом")
	}
	id, err := exec.Command("/usr/bin/plutil", "-extract", "CFBundleIdentifier", "raw", "-o", "-", filepath.Join(app, "Contents", "Info.plist")).Output()
	if err != nil || strings.TrimSpace(string(id)) != "com.hyroute.app" {
		return "", errors.New("в «Программах» под именем HyRoute.app найдено другое приложение")
	}
	m, err := update.VerifyApp(filepath.Dir(app))
	if err != nil {
		return "", err
	}
	if _, err := release.Parse(m.Version); err != nil {
		return "", err
	}
	return m.Version, nil
}

// Run as the signed-in user, before connecting to or installing the
// service. A second translocation must not cause a relaunch loop.
func prepareWindowApp(src, dst, running string, confirm func() error) (path string, relaunch bool, err error) {
	if !needsInstallation(src) {
		return src, false, nil
	}
	current, err := installedVersion(dst)
	if err != nil {
		return "", false, err
	}
	if cmp := release.Compare(current, running); current != "" && cmp >= 0 {
		return dst, cmp > 0, nil
	}
	if err := confirm(); err != nil {
		return "", false, err
	}
	// The confirmation may have been open while another installation ran.
	if now, err := installedVersion(dst); err != nil || now != current {
		return "", false, errors.New("приложение в «Программах» изменилось. Откройте HyRoute оттуда")
	}
	if err := copyBundle(src, dst, current != ""); err != nil {
		return "", false, fmt.Errorf("не удалось установить HyRoute в «Программы». Перетащите HyRoute.app туда через Finder и откройте снова: %w", err)
	}
	return dst, true, nil
}

func confirmInstall() error {
	const script = `display dialog "Чтобы HyRoute мог обновляться, установите его в «Программы». Заменить прежнюю копию, если она есть, и открыть HyRoute оттуда? Настройки сохранятся." with title "HyRoute" buttons {"Отмена", "Установить и открыть"} default button 2 cancel button 1`
	out, err := exec.Command("/usr/bin/osascript", "-e", script).CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "-128") {
			return errInstallCancelled
		}
		return errTemporaryApp
	}
	return nil
}
