//go:build !windows

package sshtest

import (
	"bytes"
	"testing"
	"time"
)

// A successful command may already have exited while the test SSH
// channel is still accepting its output.
type slowChannel struct{ data bytes.Buffer }

func (c *slowChannel) Write(p []byte) (int, error) {
	time.Sleep(400 * time.Millisecond)
	return c.data.Write(p)
}

func TestShellExecDrainsOutput(t *testing.T) {
	var out slowChannel
	var stderr bytes.Buffer
	code := ShellExec(t.Context(), "printf ready", nil, &out, &stderr)
	if code != 0 || out.data.String() != "ready" || stderr.Len() != 0 {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, out.data.String(), stderr.String())
	}
}
