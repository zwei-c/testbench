//go:build !windows

package localterm

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
)

// startLocalShell runs a plain pipe-backed shell on non-Windows hosts. The
// desktop application ships for Windows; this path keeps go test ./... and
// development on Linux functional.
func startLocalShell(spec shellSpec, cols, rows int) (shellProcess, error) {
	reader, writer, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("create shell pipe: %w", err)
	}
	cmd := exec.Command(spec.Path, spec.Args...)
	cmd.Stdout = writer
	cmd.Stderr = writer
	cmd.Env = shellEnviron()
	if cwd := shellWorkingDir(); cwd != "" {
		cmd.Dir = cwd
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return nil, fmt.Errorf("shell stdin: %w", err)
	}
	if err := cmd.Start(); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		_ = stdin.Close()
		return nil, err
	}
	// The child owns its inherited copy of the write end after Start.
	_ = writer.Close()
	return &pipeProcess{cmd: cmd, reader: reader, stdin: stdin}, nil
}

type pipeProcess struct {
	cmd    *exec.Cmd
	reader *os.File
	stdin  io.WriteCloser

	closeOnce sync.Once
}

func (p *pipeProcess) Read(buf []byte) (int, error) {
	return p.reader.Read(buf)
}

func (p *pipeProcess) Write(data []byte) (int, error) {
	return p.stdin.Write(data)
}

func (p *pipeProcess) Resize(cols, rows int) error {
	return nil
}

func (p *pipeProcess) CloseConsole() {
	_ = p.stdin.Close()
}

func (p *pipeProcess) Terminate() error {
	if p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

func (p *pipeProcess) Wait() error {
	err := p.cmd.Wait()
	if err == nil {
		return nil
	}
	if exitErr, ok := err.(*exec.ExitError); ok {
		return &ExitError{Code: exitErr.ExitCode()}
	}
	return err
}

func (p *pipeProcess) Close() error {
	p.closeOnce.Do(func() {
		_ = p.reader.Close()
		_ = p.stdin.Close()
	})
	return nil
}

// Abort releases the shell when it was never started/waited.
func (p *pipeProcess) Abort() {
	_ = p.Terminate()
	_ = p.Wait()
	_ = p.Close()
}
