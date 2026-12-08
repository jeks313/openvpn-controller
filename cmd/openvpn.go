package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// replaceAfter is how long a session must have been up before a failing
// health check counts against it. A session still negotiating is not stalled.
const replaceAfter = time.Minute

// Credentials are used to connect to the VPN. Username and password must go in "filename", OTP is
// provided at run time
type Credentials struct {
	Username    string
	Password    string
	OneTimeCode string
}

func (c Credentials) Store(filename string) error {
	// Created 0600 rather than chmod'ed after, so the password is never
	// readable by others, even briefly.
	f, err := os.OpenFile(filename, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		slog.Error("failed to create credentials file", "error", err)
		return err
	}
	// O_CREATE leaves an existing file's mode alone.
	if err := f.Chmod(0o600); err != nil {
		slog.Error("failed to chmod file", "error", err)
		f.Close()
		return err
	}
	if _, err := fmt.Fprintf(f, "%s\n%s\n", c.Username, c.Password); err != nil {
		slog.Error("failed to write credentials file", "error", err)
		f.Close()
		return err
	}
	return f.Close()
}

// OpenVPN is the main openvpn controller
type OpenVPN struct {
	configFile string
	running    bool
	cmd        *exec.Cmd
	wait       error

	// healthy reports whether the tunnel's checks pass. A connect request
	// while a session is running replaces that session when this is false,
	// instead of being refused: a stalled openvpn that never exits otherwise
	// blocks every reconnect until someone kills it by hand (2026-12-02).
	healthy func() bool
	started time.Time
	done    chan struct{}
}

// NewOpenVPN creates the struct
func NewOpenVPN(configFile string) *OpenVPN {
	return &OpenVPN{
		configFile: configFile,
	}
}

// Wait waits for the process to exit and sets the error code
func (o *OpenVPN) Wait() {
	err := o.cmd.Wait()
	o.wait = err
	o.cmd = nil
	o.running = false
}

// Start starts the opepnvpn process and provides the authentication and otp code
func (o *OpenVPN) Start(otp string) error {
	if o.cmd != nil || o.running {
		if o.healthy == nil || o.healthy() || time.Since(o.started) < replaceAfter {
			slog.Info("process already running")
			return nil
		}
		slog.Warn("process running but tunnel checks failing; replacing it",
			"up", time.Since(o.started).Round(time.Second))
		if err := o.Stop(30 * time.Second); err != nil {
			return err
		}
	}
	cmd := exec.Command("./expect.sh")
	o.cmd = cmd
	cmd.Stderr = os.Stderr

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		slog.Error("error obtaining stdout", "error", err.Error())
		return err
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		slog.Error("error obtaining stdout", "error", err.Error())
		return err
	}

	err = cmd.Start()
	if err != nil {
		slog.Error("error starting program", "path", cmd.Path, "error", err.Error())
		return err
	}

	reader := bufio.NewReader(stdout)

	go func(reader io.Reader, waitFor string, otp string) {
		var buf []byte
		var err error
		var n int

		buf = make([]byte, 1024)

		var challenge bool

		for {
			slog.Info("waiting for stdout output ...")
			n, err = reader.Read(buf)
			if err != nil {
				break
			}

			slog.Info("read bytes from subprocess", "bytes", n)

			lines := buf[:n]
			for {
				var before []byte
				var found bool

				before, lines, found = bytes.Cut(lines, []byte("\r\n"))

				if len(before) > 0 {
					slog.Info("read line from subprocess", "line", strings.TrimSpace(string(before)))
					slog.Info("found line ending", "line", found)

					if !challenge {
						slog.Debug("comparing", "line", strings.TrimSpace(string(before)), "expect", waitFor)

						// Prefix match on the trimmed line: the prompt arrives
						// with or without a trailing space depending on the
						// openvpn build, and often without its line ending.
						if strings.HasPrefix(strings.TrimSpace(string(before)), strings.TrimSpace(waitFor)) {
							slog.Info("sending otp code...")
							if _, err := io.WriteString(stdin, otp+"\n"); err != nil {
								slog.Error("failed to send otp code", "error", err)
							}
							challenge = true
							o.running = true
						}
					}
				}

				if !found {
					break
				}
			}
		}

	}(reader, "CHALLENGE: One Time Password ", otp)

	done := make(chan struct{})
	o.done = done
	o.started = time.Now()
	go func() {
		o.Wait()
		close(done)
	}()

	return err
}

// Stop ends the running session and waits for it to exit. openvpn gets
// SIGTERM directly so it runs its down script and gives the work DNS back;
// signalling expect instead would hang up the pty, which openvpn treats as
// SIGHUP, a restart that waits for a fresh one-time password.
func (o *OpenVPN) Stop(timeout time.Duration) error {
	done := o.done
	if done == nil {
		return nil
	}
	n := signalByName("openvpn", syscall.SIGTERM)
	slog.Info("sent SIGTERM to openvpn", "processes", n)
	select {
	case <-done:
		return nil
	case <-time.After(timeout):
	}
	slog.Warn("openvpn ignored SIGTERM; killing it", "timeout", timeout)
	signalByName("openvpn", syscall.SIGKILL)
	if cmd := o.cmd; cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
	select {
	case <-done:
		return nil
	case <-time.After(5 * time.Second):
		return errors.New("openvpn session did not exit")
	}
}

// signalByName sends sig to every process whose command name is name and
// returns how many it signalled. The pod has its own PID namespace, so this
// only ever sees the controller's own children.
func signalByName(name string, sig syscall.Signal) int {
	comms, _ := filepath.Glob("/proc/[0-9]*/comm")
	n := 0
	for _, c := range comms {
		b, err := os.ReadFile(c)
		if err != nil || strings.TrimSpace(string(b)) != name {
			continue
		}
		var pid int
		if _, err := fmt.Sscanf(filepath.Base(filepath.Dir(c)), "%d", &pid); err != nil {
			continue
		}
		if syscall.Kill(pid, sig) == nil {
			n++
		}
	}
	return n
}
