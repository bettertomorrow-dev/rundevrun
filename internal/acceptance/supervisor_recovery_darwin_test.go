// Tests detached TCP service recovery through the user's LaunchAgent.
package acceptance

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/bettertomorrow-dev/rundevrun/internal/procid"
	"github.com/bettertomorrow-dev/rundevrun/internal/state"
)

func TestLaunchAgentSupervisorRecovery(t *testing.T) {
	if testing.Short() {
		t.Skip("builds rundevrun and starts a LaunchAgent")
	}
	domain := fmt.Sprintf("gui/%d", os.Getuid())
	if err := exec.Command("/bin/launchctl", "print", domain).Run(); err != nil {
		t.Skipf("no GUI launchd session: %v", err)
	}
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(base, "rundevrun")
	if out, err := exec.Command("go", "build", "-o", binary, "../../cmd/rundevrun").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	store := &state.Store{Root: filepath.Join(base, "state")}
	t.Setenv("RDR_HOME", store.Root)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(base, "config"))
	run := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command(binary, args...)
		cmd.Dir = base
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
		return out
	}
	t.Cleanup(func() {
		plist := filepath.Join(store.Root, "recovery-agent.plist")
		label, err := exec.Command("/usr/bin/plutil", "-extract", "Label", "raw", "-o", "-", plist).Output()
		if err == nil {
			_ = exec.Command("/bin/launchctl", "bootout", domain+"/"+strings.TrimSpace(string(label))).Run()
		}
		cmd := exec.Command(binary, "down", "--all")
		cmd.Dir = base
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("down during cleanup: %v\n%s", err, out)
		}
	})
	fixture, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	command := strconv.Quote("exec '" + strings.ReplaceAll(fixture, "'", "'\\''") + "' -test.run=^TestPoCHTTPHelper$")
	reserved, port := reservePort(t)
	reserved.Close()
	writeConfig := func(policy string) {
		t.Helper()
		config := fmt.Sprintf(`version = 1
[project]
name = "supervisor-recovery"
[services.tunnel]
command = %s
build = "echo build >> builds"
port = %d
protocol = "tcp"
health = { tcp = true }
env = { POC_HTTP_HELPER = "1" }
recover_supervisor = true
restart = %q
restart_delay = "1s"
restart_stable_after = "60s"
`, command, port, policy)
		if err := os.WriteFile(filepath.Join(base, "rundevrun.toml"), []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
	}
	type service struct {
		State    string      `json:"state"`
		RunID    string      `json:"run_id"`
		Restarts int         `json:"restarts"`
		LastExit *state.Exit `json:"last_exit"`
	}
	wait := func(check func(service) bool) service {
		t.Helper()
		var last service
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(40 * time.Millisecond) {
			var status struct{ Results []service }
			if err := json.Unmarshal(run("status", "--json"), &status); err != nil || len(status.Results) != 1 {
				t.Fatalf("unexpected status: %+v %v", status, err)
			}
			last = status.Results[0]
			if check(last) {
				return last
			}
		}
		t.Fatalf("unexpected status: %+v", last)
		return service{}
	}
	killSupervisor := func(runID string) state.RunRecord {
		t.Helper()
		record, err := store.ReadRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		if !procid.Matches(record.Supervisor) {
			t.Fatal("fixture supervisor is unavailable")
		}
		if err := syscall.Kill(record.Supervisor.PID, syscall.SIGKILL); err != nil {
			t.Fatal(err)
		}
		return record
	}
	writeConfig("always")
	run("up", "tunnel")
	first := wait(func(s service) bool { return s.State == "ready" })
	saved := killSupervisor(first.RunID)
	wait(func(s service) bool { return s.State == "restarting" })
	recovered := wait(func(s service) bool { return s.State == "ready" && s.Restarts == 1 })
	if recovered.RunID != first.RunID || recovered.LastExit == nil || recovered.LastExit.Time.IsZero() ||
		!strings.Contains(recovered.LastExit.Reason, "supervisor disappeared") || procid.Matches(saved.Child) {
		t.Fatalf("unexpected recovery: %+v", recovered)
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	if data, err := os.ReadFile(filepath.Join(base, "builds")); err != nil || string(data) != "build\n" {
		t.Fatalf("the supervisor replacement rebuilt the service: %q %v", data, err)
	}

	killSupervisor(first.RunID)
	wait(func(s service) bool { return s.State == "restarting" })
	run("down", "tunnel")
	time.Sleep(2200 * time.Millisecond)
	stopped := wait(func(s service) bool { return s.State == "stopped" })
	if stopped.Restarts != 1 {
		t.Fatalf("replacement started after down: %+v", stopped)
	}

	writeConfig("never")
	run("up", "tunnel")
	second := wait(func(s service) bool { return s.State == "ready" && s.RunID != first.RunID })
	killSupervisor(second.RunID)
	failed := wait(func(s service) bool { return s.State == "failed" && s.LastExit != nil && !s.LastExit.Time.IsZero() })
	if failed.Restarts != 0 || failed.LastExit.LauncherAlive == nil {
		t.Fatalf("unexpected exit diagnostics: %+v", failed)
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("port held after terminal failure: %v", err)
	}
	listener.Close()
	run("up", "tunnel")
	wait(func(s service) bool { return s.State == "ready" && s.RunID != second.RunID })
}
