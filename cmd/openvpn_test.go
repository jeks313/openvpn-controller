package main

import (
	"os/exec"
	"testing"
	"time"
)

func TestStopWithoutSessionIsNoop(t *testing.T) {
	if err := NewOpenVPN("").Stop(time.Second); err != nil {
		t.Fatalf("Stop with nothing running: %v", err)
	}
}

func TestSignalByNameFindsOnlyThatName(t *testing.T) {
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skip("no sleep binary:", err)
	}
	defer cmd.Process.Kill()
	if n := signalByName("no-such-process-name", 0); n != 0 {
		t.Fatalf("signalled %d processes for a name nothing has", n)
	}
	if n := signalByName("sleep", 0); n < 1 {
		t.Fatalf("signal 0 reached %d sleep processes, want at least 1", n)
	}
}

func TestStartKeepsHealthyOrYoungSession(t *testing.T) {
	o := NewOpenVPN("")
	o.running = true
	o.started = time.Now()
	o.healthy = func() bool { return false }
	// Young: a failing check during negotiation must not replace the session.
	if err := o.Start("000000"); err != nil || !o.running {
		t.Fatalf("young session replaced: err=%v running=%v", err, o.running)
	}
	o.started = time.Now().Add(-2 * replaceAfter)
	o.healthy = func() bool { return true }
	if err := o.Start("000000"); err != nil || !o.running {
		t.Fatalf("healthy session replaced: err=%v running=%v", err, o.running)
	}
}

func TestStopEndsSession(t *testing.T) {
	o := NewOpenVPN("")
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Skip("no sleep binary:", err)
	}
	o.cmd = cmd
	o.running = true
	done := make(chan struct{})
	o.done = done
	go func() { o.Wait(); close(done) }()
	// No process is named openvpn here, so Stop falls through to killing
	// the session's own command.
	if err := o.Stop(100 * time.Millisecond); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if o.running || o.cmd != nil {
		t.Fatalf("session still marked running after Stop")
	}
}
