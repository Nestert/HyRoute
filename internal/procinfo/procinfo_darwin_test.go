//go:build darwin

package procinfo

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestDarwinSelf(t *testing.T) {
	c := NewCache()
	in := c.Get(uint32(os.Getpid()))
	if in == nil || in.Path == "" || !strings.HasSuffix(in.Name, ".test") || in.Created == 0 {
		t.Fatalf("%+v", in)
	}
	c.Track()
	if in := c.Get(uint32(os.Getpid())); in.Parent == nil || in.Parent.PID != uint32(os.Getppid()) {
		t.Fatalf("parent %+v", in.Parent)
	}
}

// On Darwin exec replaces the program but keeps its PID and start time.
// Synchronize with stdout so both lookups observe the intended program.
func TestDarwinExec(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "echo ready; read start; exec /bin/cat")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer cmd.Wait()
	defer in.Close()
	sc := bufio.NewScanner(out)
	if !sc.Scan() || sc.Text() != "ready" {
		t.Fatal("shell did not start")
	}
	c := NewCache()
	pid := uint32(cmd.Process.Pid)
	before := c.Get(pid)
	if before.Path == "" || before.Name == "cat" {
		t.Fatalf("unexpected shell: %+v", before)
	}
	if _, err := io.WriteString(in, "start\nready\n"); err != nil {
		t.Fatal(err)
	}
	if !sc.Scan() || sc.Text() != "ready" {
		t.Fatal("cat did not start")
	}
	if got := c.Get(pid); got.Name != "cat" || got.Created != before.Created {
		t.Fatalf("after exec: %+v, before: %+v", got, before)
	}
}
