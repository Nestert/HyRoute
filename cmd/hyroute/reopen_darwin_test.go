//go:build darwin && cgo

package main

import (
	"bufio"
	"context"
	"fmt"
	"os/exec"
	"testing"
	"time"
)

func TestReopenWaitsForExit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	old := exec.CommandContext(ctx, "/bin/cat")
	in, err := old.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Start(); err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	// Report each sleep, so the test can release the old process only
	// after the initial delay and the first check of its PID.
	const app = "/Applications/Test Folder/HyRoute.app"
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "sleep() { echo waiting; /bin/sleep 0.1; }\n"+reopenScript,
		app, fmt.Sprint(old.Process.Pid), "/bin/echo")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(out)
	for range 2 {
		if !sc.Scan() || sc.Text() != "waiting" {
			t.Fatalf("reopened before exit: %q", sc.Text())
		}
	}
	in.Close()
	if err := old.Wait(); err != nil {
		t.Fatal(err)
	}
	var last string
	for sc.Scan() {
		last = sc.Text()
	}
	if err := cmd.Wait(); err != nil || last != app {
		t.Fatalf("reopen: %q, %v", last, err)
	}
}
