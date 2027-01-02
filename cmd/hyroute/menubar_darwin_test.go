//go:build darwin && cgo

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestMenubarKickstart(t *testing.T) {
	// Inspect the request without starting or stopping any real job.
	target := fmt.Sprintf("gui/%d/com.hyroute.menubar", os.Getuid())
	for _, tc := range []struct {
		job     string
		restart bool
		want    []string
	}{
		{"", false, []string{"/bin/launchctl", "kickstart", target}},
		{menubarLabel, true, []string{"/bin/launchctl", "kickstart", "-k", target}},
		{"", true, nil},
		{"other", true, nil},
	} {
		t.Setenv("XPC_SERVICE_NAME", tc.job)
		cmd := menubarKickstart(t.Context(), tc.restart)
		var got []string
		if cmd != nil {
			got = cmd.Args
		}
		if !slices.Equal(got, tc.want) {
			t.Errorf("job=%q restart=%t: got %q, want %q", tc.job, tc.restart, got, tc.want)
		}
	}
}

func TestMenubarLegacyExec(t *testing.T) {
	path := filepath.Join(t.TempDir(), "HyRoute")
	if menubarLegacyExec(path) {
		t.Fatal("restart on a failed stat")
	}
	// An older release installed this file after the process started,
	// then exec'd it without changing the PID.
	if err := os.WriteFile(path, []byte("updated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if !menubarLegacyExec(path) {
		t.Fatal("missed in-place update")
	}
	for _, stamp := range []time.Time{time.Unix(1, 0), time.Now().Add(time.Hour)} {
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
		if menubarLegacyExec(path) {
			t.Fatalf("restart loop with executable timestamp %v", stamp)
		}
	}
}
