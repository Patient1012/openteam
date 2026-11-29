// Package process manages local subprocesses with piped stdio. It contains no
// harness protocol knowledge; adapters own framing and translation.
package process

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"
)

// ErrStopped is returned when writing to a stopped process.
var ErrStopped = errors.New("process is stopped")

// Config describes how to launch a local process.
type Config struct {
	Command     string
	Args        []string
	Env         []string
	Dir         string
	Stderr      io.Writer
	StopTimeout time.Duration
}

// Line is one stdout line, or an error encountered while reading.
type Line struct {
	Text string
	Err  error
}

// Process owns a running child process and its stdio pipes.
type Process struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  io.Writer
	done    chan struct{}
	waitErr error

	mu       sync.Mutex
	stopping bool
	stopOnce sync.Once
}

// Start launches a child process. Context is not retained: callers tie a
// process to a context by stopping it when that context is cancelled.
func Start(cfg Config) (*Process, error) {
	if cfg.Command == "" {
		return nil, errors.New("process: command is required")
	}
	cmd := exec.Command(cfg.Command, cfg.Args...)
	if len(cfg.Env) > 0 {
		cmd.Env = append(cmd.Environ(), cfg.Env...)
	}
	if cfg.Dir != "" {
		cmd.Dir = cfg.Dir
	}
	if cfg.Stderr != nil {
		cmd.Stderr = cfg.Stderr
	} else {
		cmd.Stderr = io.Discard
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("process: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("process: stdout pipe: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("process: start %q: %w", cfg.Command, err)
	}

	p := &Process{
		cmd:    cmd,
		stdin:  stdin,
		done:   make(chan struct{}),
		stderr: cfg.Stderr,
	}
	go func() {
		p.waitErr = cmd.Wait()
		close(p.done)
	}()
	// Keep the stdout pipe referenced by the process so readers can access it.
	p.stdout = stdout
	return p, nil
}

// PID returns the child's process ID.
func (p *Process) PID() int {
	if p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// WriteLine writes one newline-terminated frame to stdin.
func (p *Process) WriteLine(line string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopping {
		return ErrStopped
	}
	if _, err := io.WriteString(p.stdin, line+"\n"); err != nil {
		return fmt.Errorf("process: write: %w", err)
	}
	return nil
}

// Lines reads newline-delimited frames from stdout until EOF. The returned
// channel is closed on EOF or cancellation. Called at most once per process.
func (p *Process) Lines(ctx context.Context) <-chan Line {
	out := make(chan Line)
	go func() {
		defer close(out)
		scanner := bufio.NewScanner(p.stdout)
		scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			select {
			case out <- Line{Text: scanner.Text()}:
			case <-ctx.Done():
				return
			}
		}
		if err := scanner.Err(); err != nil {
			select {
			case out <- Line{Err: fmt.Errorf("process: read stdout: %w", err)}:
			case <-ctx.Done():
			}
		}
	}()
	return out
}

// Wait blocks until the child exits and returns its exit error, if any.
func (p *Process) Wait() error {
	<-p.done
	return p.waitErr
}

// Stop closes stdin, waits up to cfg.StopTimeout (default 2s), then kills the
// child. It is idempotent and never returns an exit status as an error.
func (p *Process) Stop(timeout time.Duration) error {
	p.stopOnce.Do(func() {
		p.mu.Lock()
		p.stopping = true
		_ = p.stdin.Close()
		p.mu.Unlock()

		if timeout <= 0 {
			timeout = 2 * time.Second
		}
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		select {
		case <-p.done:
		case <-timer.C:
			if p.cmd.Process != nil {
				_ = p.cmd.Process.Kill()
			}
			<-p.done
		}
	})
	return nil
}

// Kill terminates the child immediately and waits for it to exit.
func (p *Process) Kill() error {
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
	<-p.done
	return nil
}
