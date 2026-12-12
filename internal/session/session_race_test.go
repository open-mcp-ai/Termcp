package session

import (
	"context"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/open-mcp-ai/termcp/internal/sshserver"
	"github.com/open-mcp-ai/termcp/pkg/api"
)

func startRaceTestServer(t *testing.T) *sshserver.Server {
	t.Helper()
	srv := sshserver.New()
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Stop() })
	return srv
}

func raceTestShell() string {
	if runtime.GOOS == "windows" {
		return "powershell.exe"
	}
	return "bash"
}

func raceTestShellArgs() []string {
	if runtime.GOOS == "windows" {
		return []string{"-NoLogo", "-NoProfile"}
	}
	return nil
}

func raceTestInput(s string) string {
	if runtime.GOOS == "windows" {
		return s + "\r\n"
	}
	return s + "\n"
}

func raceTestInteractiveOutputCommand(s string) string {
	if runtime.GOOS == "windows" {
		return "Write-Output " + s
	}
	return "echo " + s
}

func raceTestSleepCommand(seconds string) (string, []string) {
	if runtime.GOOS == "windows" {
		return "powershell.exe", []string{"-NoProfile", "-Command", "Start-Sleep -Seconds " + seconds}
	}
	return "sleep", []string{seconds}
}

func TestRace_ConcurrentSendInput(t *testing.T) {
	srv := startRaceTestServer(t)

	s, err := New(srv, Config{Command: raceTestShell(), Args: raceTestShellArgs(), Mode: api.ModePTY, Rows: 24, Cols: 80}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Terminate(true, 0)

	// READY IS A STATE, NOT A DURATION: the sends below race each other, not the shell's
	// start, so wait for the shell to have said something before racing them.
	waitFor(t, 15*time.Second, func() bool {
		out, _, err := s.PrimaryShell().OutputByteRange(0, 1<<20)
		return err == nil && len(out) > 0
	}, "the pty shell to produce its first output")

	var wg sync.WaitGroup
	errCount := int64(0)

	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			err := s.PrimaryShell().SendTerminalBytes([]byte(raceTestInput(raceTestInteractiveOutputCommand("concurrent"+strings.Repeat(" ", id%3)))), false)
			if err != nil {
				atomic.AddInt64(&errCount, 1)
			}
		}(i)
	}
	wg.Wait()

	t.Logf("concurrent sends completed, %d errors (expected ~0)", atomic.LoadInt64(&errCount))
}

func TestRace_SendInputDuringTerminate(t *testing.T) {
	srv := startRaceTestServer(t)

	s, err := New(srv, Config{Command: raceTestShell(), Args: raceTestShellArgs(), Mode: api.ModePTY, Rows: 24, Cols: 80}, nil)
	if err != nil {
		t.Fatal(err)
	}

	waitFor(t, 15*time.Second, func() bool {
		out, _, err := s.PrimaryShell().OutputByteRange(0, 1<<20)
		return err == nil && len(out) > 0
	}, "the pty shell to produce its first output")

	var wg sync.WaitGroup
	errCount := int64(0)

	wg.Add(2)
	go func() {
		defer wg.Done()
		time.Sleep(50 * time.Millisecond)
		s.Terminate(true, 0)
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			err := s.PrimaryShell().SendTerminalBytes([]byte(raceTestInput(raceTestInteractiveOutputCommand("race_test"))), false)
			if err != nil {
				atomic.AddInt64(&errCount, 1)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	wg.Wait()

	// THE SESSION LEAVING "RUNNING" IS THE TEARDOWN'S STATE: `Info` after a force-terminate
	// must still answer, and it can only be asked once the terminate has taken effect.
	waitFor(t, 10*time.Second, func() bool { return s.Info().Status != api.SessionRunning },
		"the session to leave running after terminate")
	info := s.Info()
	if info.ID == "" {
		t.Fatal("expected session to still exist")
	}
	t.Logf("send-during-terminate completed, %d send errors (expected some)", atomic.LoadInt64(&errCount))
}

func TestRace_ConcurrentTerminate(t *testing.T) {
	srv := startRaceTestServer(t)

	command, args := raceTestSleepCommand("60")
	s, err := New(srv, Config{Command: command, Args: args, Mode: api.ModePipe, Rows: 24, Cols: 80}, nil)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.Terminate(false, 1*time.Second)
		}()
	}
	wg.Wait()

	waitFor(t, 10*time.Second, func() bool { return s.Info().Status != api.SessionRunning },
		"the session to leave running after concurrent terminates")
	info := s.Info()
	if info.ID == "" {
		t.Fatal("expected session to still exist after concurrent terminate")
	}
}

func TestRace_ConcurrentReadWrite(t *testing.T) {
	srv := startRaceTestServer(t)

	s, err := New(srv, Config{Command: raceTestShell(), Args: raceTestShellArgs(), Mode: api.ModePTY, Rows: 24, Cols: 80}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Terminate(true, 0)

	waitFor(t, 15*time.Second, func() bool {
		out, _, err := s.PrimaryShell().OutputByteRange(0, 1<<20)
		return err == nil && len(out) > 0
	}, "the pty shell to produce its first output")

	var wg sync.WaitGroup

	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				s.PrimaryShell().SendTerminalBytes([]byte(raceTestInput(raceTestInteractiveOutputCommand("rw"+strings.Repeat(" ", id)))), false)
				time.Sleep(20 * time.Millisecond)
			}
		}(i)
	}

	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				s.ReadOutput(context.Background(), 200*time.Millisecond, true, 0, 0)
			}
		}()
	}

	wg.Wait()
}

func TestRace_ConcurrentInfoAndTerminate(t *testing.T) {
	srv := startRaceTestServer(t)

	command, args := raceTestSleepCommand("60")
	s, err := New(srv, Config{Command: command, Args: args, Mode: api.ModePipe, Rows: 24, Cols: 80}, nil)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup

	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				info := s.Info()
				_ = info.Status
				time.Sleep(5 * time.Millisecond)
			}
		}()
	}

	wg.Add(1)
	go func() {
		defer wg.Done()
		time.Sleep(100 * time.Millisecond)
		s.Terminate(true, 0)
	}()

	wg.Wait()
}
