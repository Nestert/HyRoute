//go:build darwin

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/lardan099/hyroute/internal/app"
)

func TestIsProgram(t *testing.T) {
	d := t.TempDir()
	mk := func(name string, dir bool, mode os.FileMode) string {
		p := filepath.Join(d, name)
		if dir {
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
		} else if err := os.WriteFile(p, []byte("x"), mode); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for p, want := range map[string]bool{
		mk("Discord.app", true, 0):    true,
		mk("folder", true, 0):         false,
		mk("tool", false, 0o755):      true,
		mk("notes.txt", false, 0o644): false,
		filepath.Join(d, "missing"):   false,
	} {
		if got := isProgram(p); got != want {
			t.Errorf("%s: %v", filepath.Base(p), got)
		}
	}
}

func TestReplaceBundle(t *testing.T) {
	d := t.TempDir()
	write := func(app, content string) {
		p := filepath.Join(d, app, "Contents", "MacOS", "HyRoute")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("new/HyRoute.app", "new")
	write("Applications/HyRoute.app", "old")
	target := filepath.Join(d, "Applications", "HyRoute.app")
	for _, suffix := range []string{".new", ".old"} {
		if err := os.WriteFile(target+suffix, []byte("unrelated"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := replaceBundle(filepath.Join(d, "missing"), target); err == nil {
		t.Fatal("accepted a missing source")
	}
	if b, err := os.ReadFile(filepath.Join(target, "Contents", "MacOS", "HyRoute")); err != nil || string(b) != "old" {
		t.Fatalf("failed update damaged the old app: %q, %v", b, err)
	}
	if err := replaceBundle(filepath.Join(d, "new", "HyRoute.app"), target); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(target, "Contents", "MacOS", "HyRoute"))
	if string(b) != "new" {
		t.Fatalf("%q", b)
	}
	for _, left := range []string{".new", ".old"} {
		if b, err := os.ReadFile(target + left); err != nil || string(b) != "unrelated" {
			t.Errorf("changed %s: %q, %v", left, b, err)
		}
	}
	if files, err := os.ReadDir(filepath.Dir(target)); err != nil || len(files) != 3 {
		t.Fatalf("temporary files left: %v, %v", files, err)
	}
	if err := replaceBundle(filepath.Join(d, "new", "HyRoute.app"), filepath.Join(d, "Other.app")); err == nil {
		t.Fatal("replaced an app of another name")
	}
}

func TestApplyAppUpdateGuard(t *testing.T) {
	g := &GUI{ctl: &app.Controller{}}
	g.updating.Store(true)
	if err := g.ApplyAppUpdate(); err == nil || !g.updating.Load() {
		t.Fatal("second update was not rejected")
	}
	g.updating.Store(false)
	if err := g.ApplyAppUpdate(); err == nil || g.updating.Load() {
		t.Fatal("failed preparation must allow retry")
	}
}
