package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/lardan099/hyroute/internal/uirpc"
	"github.com/lardan099/hyroute/internal/update"
)

func mockMacApp(t *testing.T, path, v string) {
	t.Helper()
	for _, name := range update.AppFiles {
		file := filepath.Join(path, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(v), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>com.hyroute.app</string>
<key>CFBundleShortVersionString</key><string>%s</string>
</dict></plist>`, v)
	if err := os.WriteFile(filepath.Join(path, "Contents/Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTemporaryAppInstall(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "AppTranslocation", "uuid", "d", update.AppBundle)
	dst := filepath.Join(root, "Applications", update.AppBundle)
	mockMacApp(t, src, "1.3.50")
	mockMacApp(t, dst, "1.3.48")
	check := func(want string) {
		t.Helper()
		if v, err := installedVersion(dst); err != nil || v != want {
			t.Fatalf("installed %q, want %q: %v", v, want, err)
		}
	}
	if _, _, err := prepareWindowApp(src, dst, "v1.3.50", func() error { return errInstallCancelled }); !errors.Is(err, errInstallCancelled) {
		t.Fatalf("cancel: %v", err)
	}
	check("v1.3.48")
	asked := 0
	confirm := func() error { asked++; return nil }
	path, again, err := prepareWindowApp(src, dst, "v1.3.50", confirm)
	if err != nil || path != dst || !again {
		t.Fatalf("install: %q %v %v", path, again, err)
	}
	check("v1.3.50")
	for _, tc := range []struct {
		path, version string
		reopen        bool
	}{{dst, "v1.3.50", false}, {src, "v1.3.50", false}, {src, "v1.3.48", true}} {
		got, again, err := prepareWindowApp(tc.path, dst, tc.version, confirm)
		if err != nil || got != dst || again != tc.reopen || asked != 1 {
			t.Errorf("%+v: %s %v prompts=%d %v", tc, got, again, asked, err)
		}
	}
	check("v1.3.50")
}

func TestInstallLeavesOtherFilesAlone(t *testing.T) {
	d := t.TempDir()
	src := filepath.Join(d, "HyRoute 2.app")
	dst := filepath.Join(d, update.AppBundle)
	mockMacApp(t, src, "1.3.50")
	if err := os.Symlink(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, _, err := prepareWindowApp(src, dst, "v1.3.50", func() error { return nil }); err == nil {
		t.Fatal("accepted a symlink")
	}
	if err := copyBundle(src, dst, false); err == nil {
		t.Fatal("overwrote a destination that appeared during install")
	}
	if to, err := os.Readlink(dst); err != nil || to != src {
		t.Fatal("changed the link")
	}
}

func TestUpdateTargetBeforeServiceInstall(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := &uirpc.Peer{}
	h := &winHost{peers: []*uirpc.Peer{p}, apps: map[*uirpc.Peer]string{}, users: map[*uirpc.Peer]fileUser{p: {ok: true, uid: uint32(os.Getuid())}}}
	if _, err := h.updateTarget(p); err == nil {
		t.Fatal("accepted missing destination")
	}
	h.apps[p] = filepath.Join(root, "AppTranslocation", "uuid", "d", update.AppBundle)
	mockMacApp(t, h.apps[p], "1.3.48")
	if _, err := h.updateTarget(p); !errors.Is(err, errTemporaryApp) {
		t.Fatalf("temporary destination: %v", err)
	}
	h.apps[p] = filepath.Join(root, "Applications", update.AppBundle)
	mockMacApp(t, h.apps[p], "1.3.50")
	if path, err := h.updateTarget(p); path != h.apps[p] || err != nil {
		t.Fatalf("installed destination: %q %v", path, err)
	}
	other := &uirpc.Peer{}
	h.peers = append(h.peers, other)
	h.apps[other] = filepath.Join(root, "Other", update.AppBundle)
	h.users[other] = h.users[p]
	mockMacApp(t, h.apps[other], "1.3.50")
	if path, err := h.updateTarget(p); err != nil || path != h.apps[p] {
		t.Fatalf("newest window stole the update: %q %v", path, err)
	}
	h.menubar = map[*uirpc.Peer]bool{other: true}
	if _, err := h.updateTarget(other); err == nil {
		t.Fatal("menu bar selected a destination")
	}
	delete(h.users, p)
	if _, err := h.updateTarget(p); err == nil {
		t.Fatal("used a closed requester's path")
	}
	h.peers = nil
	if _, err := h.updateTarget(h.current()); err == nil {
		t.Fatal("accepted a closed window's path")
	}
}

// Run from test-macos-bundle.sh with the actual signed universal app.
func TestPackagedAppInstall(t *testing.T) {
	app := os.Getenv("HYROUTE_TEST_MAC_APP")
	if app == "" {
		t.Skip("requires packaged HyRoute.app")
	}
	src := filepath.Join(t.TempDir(), "AppTranslocation", "uuid", "d", update.AppBundle)
	dst := filepath.Join(t.TempDir(), update.AppBundle)
	if err := os.MkdirAll(filepath.Dir(src), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("/usr/bin/ditto", app, src).CombinedOutput(); err != nil {
		t.Fatalf("fixture: %v %s", err, out)
	}
	parent := filepath.Dir(src)
	if err := os.Chmod(parent, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(parent, 0o755)
	m, err := update.VerifyApp(parent)
	if err != nil {
		t.Fatal(err)
	}
	path, again, err := prepareWindowApp(src, dst, m.Version, func() error { return nil })
	if err != nil || !again || path != dst {
		t.Fatalf("install: %s %v %v", path, again, err)
	}
	if err := replaceBundle(src, dst); err != nil {
		t.Fatalf("next update: %v", err)
	}
	if got, err := update.VerifyApp(filepath.Dir(dst)); err != nil || got.Version != m.Version {
		t.Fatalf("installed version: %s, %v", got.Version, err)
	}
	if out, err := exec.Command("/usr/bin/codesign", "--verify", "--deep", "--strict", dst).CombinedOutput(); err != nil {
		t.Fatalf("installed signature: %v %s", err, out)
	}
}
