package process_test

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/noah/openteam/internal/process"
)

func TestMain(m *testing.M) {
	if os.Getenv("OPENTEAM_PROCESS_HELPER") == "1" {
		helperMain()
		return
	}
	os.Exit(m.Run())
}

func helperMain() {
	scanner := bufio.NewScanner(os.Stdin)
	stubborn := os.Getenv("OPENTEAM_HELPER_STUBBORN") == "1"
	for scanner.Scan() {
		switch scanner.Text() {
		case "ping":
			fmt.Println("pong")
		case "stay":
			if stubborn {
				for {
					time.Sleep(time.Second)
				}
			}
		case "exit":
			return
		}
	}
	if stubborn {
		for {
			time.Sleep(time.Second)
		}
	}
}

func startHelper(t *testing.T, stubborn bool) *process.Process {
	t.Helper()
	env := []string{"OPENTEAM_PROCESS_HELPER=1"}
	if stubborn {
		env = append(env, "OPENTEAM_HELPER_STUBBORN=1")
	}
	p, err := process.Start(process.Config{
		Command:     os.Args[0],
		Env:         env,
		StopTimeout: 200 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("start helper: %v", err)
	}
	t.Cleanup(func() { _ = p.Stop(200 * time.Millisecond) })
	return p
}

func TestProcessRoundTripAndStop(t *testing.T) {
	p := startHelper(t, false)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines := p.Lines(ctx)

	if err := p.WriteLine("ping"); err != nil {
		t.Fatalf("write: %v", err)
	}
	select {
	case line := <-lines:
		if line.Err != nil || line.Text != "pong" {
			t.Fatalf("unexpected line: %+v", line)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no pong received")
	}

	pid := p.PID()
	if pid <= 0 {
		t.Fatalf("invalid pid: %d", pid)
	}
	if err := p.Stop(time.Second); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := p.Wait(); err != nil {
		t.Fatalf("wait after stop: %v", err)
	}
	if err := p.WriteLine("ping"); err != process.ErrStopped {
		t.Fatalf("write after stop: %v", err)
	}
}

func TestProcessKillsStubbornChild(t *testing.T) {
	p := startHelper(t, true)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = p.Lines(ctx)
	if err := p.WriteLine("stay"); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := p.Stop(100 * time.Millisecond); err != nil {
		t.Fatalf("stop: %v", err)
	}
	done := make(chan struct{})
	go func() {
		_ = p.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("child did not exit after timeout kill")
	}
}

func TestProcessRequiresCommand(t *testing.T) {
	if _, err := process.Start(process.Config{}); err == nil {
		t.Fatal("empty command should fail")
	}
}
