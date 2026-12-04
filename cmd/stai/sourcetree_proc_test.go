package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type processFixture struct {
	ID                      string `json:"id"`
	ProcessName             string `json:"process_name"`
	PgrepSourcetreeCommand  string `json:"pgrep_sourcetree_command"`
	PgrepSourcetreeExit     int    `json:"pgrep_sourcetree_exit"`
	PgrepSourceTreeCommand  string `json:"pgrep_source_tree_command"`
	PgrepSourceTreeExit     int    `json:"pgrep_source_tree_exit"`
	SourceTreeOnlyWouldMiss bool   `json:"source_tree_only_would_miss"`
	InstallCommand          string `json:"install_command"`
	InstallExitCode         int    `json:"install_exit_code"`
	InstallStderr           string `json:"install_stderr"`
	DoctorCommand           string `json:"doctor_command"`
	DoctorExitCode          int    `json:"doctor_exit_code"`
	Warning                 string `json:"warning"`
	ExpectWarning           bool   `json:"expect_warning"`
}

func TestInstallDoctorProcessNameFixtures(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("SourceTree process detection is macOS-only")
	}
	ids := []string{
		"install-doctor-process-name-sourcetree",
		"install-doctor-process-name-legacy-SourceTree",
		"install-doctor-process-name-quit",
	}
	for _, id := range ids {
		t.Run(id, func(t *testing.T) {
			var fx processFixture
			readJSONFixture(t, id, &fx)
			if fx.ID != id {
				t.Fatalf("fixture id = %q", fx.ID)
			}
			if fx.InstallCommand != "stai install" || fx.DoctorCommand != "stai doctor" {
				t.Fatalf("commands = %q / %q", fx.InstallCommand, fx.DoctorCommand)
			}
			if fx.PgrepSourcetreeCommand != "pgrep -x Sourcetree" || fx.PgrepSourceTreeCommand != "pgrep -x SourceTree" {
				t.Fatalf("detect commands = %q / %q", fx.PgrepSourcetreeCommand, fx.PgrepSourceTreeCommand)
			}
			runProcessNameFixture(t, fx)
		})
	}
}

func runProcessNameFixture(t *testing.T, fx processFixture) {
	t.Helper()
	// Check whether the host machine already has a real Sourcetree/SourceTree
	// process running before spawning fixture processes. When the host is clean
	// (e.g. CI), we verify the real `pgrep -x` binary end-to-end; when the
	// developer has SourceTree open locally, we still verify `pgrep -x` against
	// any spawned fixture PID and isolate install/doctor via pgrepExact so
	// unrelated host apps cannot cause false failures.
	hostSTCode, _ := runPgrep(t, "Sourcetree")
	hostLegacyCode, _ := runPgrep(t, "SourceTree")
	hostClean := hostSTCode != 0 && hostLegacyCode != 0

	if fx.ProcessName != "" {
		pid := startNamedSleep(t, fx.ProcessName)
		if !hostClean {
			// Verify the spawned PID itself matches the exact name and not the opposite casing.
			wantMatch := fx.ProcessName
			otherName := "SourceTree"
			if wantMatch == "SourceTree" {
				otherName = "Sourcetree"
			}
			if !pgrepMatchesPID(t, wantMatch, pid) {
				t.Fatalf("pgrep -x %s did not match spawned pid %d", wantMatch, pid)
			}
			if pgrepMatchesPID(t, otherName, pid) {
				t.Fatalf("pgrep -x %s unexpectedly matched spawned %s pid %d", otherName, wantMatch, pid)
			}
		}
	}

	if hostClean {
		stExit, stOut := runPgrep(t, "Sourcetree")
		legacyExit, legacyOut := runPgrep(t, "SourceTree")
		if stExit != fx.PgrepSourcetreeExit {
			t.Fatalf("pgrep -x Sourcetree exit = %d, output %q, want %d", stExit, stOut, fx.PgrepSourcetreeExit)
		}
		if legacyExit != fx.PgrepSourceTreeExit {
			t.Fatalf("pgrep -x SourceTree exit = %d, output %q, want %d", legacyExit, legacyOut, fx.PgrepSourceTreeExit)
		}
		onlySourceTreeMatches := legacyExit == 0
		missedBySourceTreeOnly := fx.ProcessName == "Sourcetree" && stExit == 0 && !onlySourceTreeMatches
		if missedBySourceTreeOnly != fx.SourceTreeOnlyWouldMiss {
			t.Fatalf("source_tree_only_would_miss = %v, pgrep Sourcetree=%d %q SourceTree=%d %q",
				fx.SourceTreeOnlyWouldMiss, stExit, stOut, legacyExit, legacyOut)
		}
	} else {
		prevPgrep := pgrepExact
		pgrepExact = func(name string) (bool, error) {
			switch name {
			case "Sourcetree":
				return fx.PgrepSourcetreeExit == 0, nil
			case "SourceTree":
				return fx.PgrepSourceTreeExit == 0, nil
			default:
				return false, nil
			}
		}
		t.Cleanup(func() { pgrepExact = prevPgrep })
	}

	repo := initRepo(t)
	home := isolateHome(t)
	writeGlobalConfig(t, home)
	t.Setenv("STAI_BASE_URL", "http://127.0.0.1:1")
	chdir(t, repo)
	restoreInstall := installSourceTreeActionsFn
	installSourceTreeActionsFn = func(exe string, actions []staiAction) error {
		return os.WriteFile(filepath.Join(repo, "plist-write-attempted"), []byte(exe), 0o644)
	}
	t.Cleanup(func() { installSourceTreeActionsFn = restoreInstall })
	restoreCount := countSourceTreeActionsFn
	countSourceTreeActionsFn = func(string, ...string) (int, error) { return 0, nil }
	t.Cleanup(func() { countSourceTreeActionsFn = restoreCount })
	restoreInteractive := sourceTreeInstallInteractiveFn
	sourceTreeInstallInteractiveFn = func() bool { return true }
	t.Cleanup(func() { sourceTreeInstallInteractiveFn = restoreInteractive })

	installErr := pipeStderr(t)
	installCode := runExit(func() { cmdInstall(nil) })
	if installCode != fx.InstallExitCode {
		t.Fatalf("install exit = %d, want %d\nstderr:\n%s", installCode, fx.InstallExitCode, installErr.String())
	}
	if installErr.String() != fx.InstallStderr {
		t.Fatalf("install stderr = %q, want %q", installErr.String(), fx.InstallStderr)
	}
	if fx.ExpectWarning && !strings.Contains(installErr.String(), fx.Warning) {
		t.Fatalf("install stderr missing warning:\n%s", installErr.String())
	}
	if !fx.ExpectWarning && strings.Contains(installErr.String(), fx.Warning) {
		t.Fatalf("install stderr has warning while quit:\n%s", installErr.String())
	}
	if _, err := os.Stat(filepath.Join(repo, "plist-write-attempted")); err != nil {
		t.Fatalf("install did not continue to the plist write: %v", err)
	}
	hook, err := os.ReadFile(filepath.Join(repo, ".git", "hooks", "prepare-commit-msg"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hook), staiHookMarker) {
		t.Fatal("prepare-commit-msg hook was not written")
	}

	doctorOut := pipeStdout(t)
	doctorErr := pipeStderr(t)
	doctorCode := runExit(func() { cmdDoctor(nil) })
	if doctorCode != fx.DoctorExitCode {
		t.Fatalf("doctor exit = %d, want %d\nstdout:\n%s\nstderr:\n%s",
			doctorCode, fx.DoctorExitCode, doctorOut.String(), doctorErr.String())
	}
	combined := doctorOut.String() + doctorErr.String()
	if fx.ExpectWarning && !strings.Contains(combined, fx.Warning) {
		t.Fatalf("doctor output missing warning:\n%s", combined)
	}
	if !fx.ExpectWarning && strings.Contains(combined, fx.Warning) {
		t.Fatalf("doctor output has warning while quit:\n%s", combined)
	}
}

func TestSourceTreeDetectRejectsInexactNames(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("SourceTree process detection is macOS-only")
	}
	pidLower := startNamedSleep(t, "sourcetree")
	pidSuffix := startNamedSleep(t, "SourcetreeX")
	for _, name := range []string{"Sourcetree", "SourceTree"} {
		if pgrepMatchesPID(t, name, pidLower) || pgrepMatchesPID(t, name, pidSuffix) {
			t.Fatalf("pgrep -x %s matched inexact spawned pid (%d / %d)", name, pidLower, pidSuffix)
		}
	}
	// Isolate cmdInstall's warning check to only the spawned test PIDs so a real
	// SourceTree running on the developer's host does not mask the assertion.
	prevPgrep := pgrepExact
	pgrepExact = func(name string) (bool, error) {
		return pgrepMatchesPID(t, name, pidLower) || pgrepMatchesPID(t, name, pidSuffix), nil
	}
	t.Cleanup(func() { pgrepExact = prevPgrep })
	repo := initRepo(t)
	home := isolateHome(t)
	writeGlobalConfig(t, home)
	chdir(t, repo)
	restore := installSourceTreeActionsFn
	installSourceTreeActionsFn = func(string, []staiAction) error {
		return os.WriteFile(filepath.Join(repo, "plist-write-attempted"), []byte("x"), 0o644)
	}
	t.Cleanup(func() { installSourceTreeActionsFn = restore })
	restoreInteractive := sourceTreeInstallInteractiveFn
	sourceTreeInstallInteractiveFn = func() bool { return true }
	t.Cleanup(func() { sourceTreeInstallInteractiveFn = restoreInteractive })

	stderr := pipeStderr(t)
	code := runExit(func() { cmdInstall(nil) })
	if code != 0 {
		t.Fatalf("exit = %d, stderr %s", code, stderr.String())
	}
	if strings.Contains(stderr.String(), "正在运行的 SourceTree") {
		t.Fatalf("inexact process names produced the running warning:\n%s", stderr.String())
	}
}

func TestDocsNameBothProcessChecks(t *testing.T) {
	root := moduleRoot(t)
	for _, rel := range []string{"README.md", "README.en.md", "INSTALL.md", "INSTALL.en.md"} {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		body := string(b)
		if !strings.Contains(body, "pgrep -x Sourcetree") || !strings.Contains(body, "pgrep -x SourceTree") {
			t.Errorf("%s does not name both exact pgrep checks", rel)
		}
	}
	zh, err := os.ReadFile(filepath.Join(root, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(zh), "核对版本为 4.2.21（macOS）") {
		t.Error("AC-8 version sentence in README.md is no longer separately present")
	}
	en, err := os.ReadFile(filepath.Join(root, "README.en.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(en), "check version 4.2.21 (macOS)") || !strings.Contains(string(en), "limited to 4.2.21 (macOS)") {
		t.Error("AC-8 version sentences in README.en.md are no longer separately present")
	}
}

func writeGlobalConfig(t *testing.T, home string) {
	t.Helper()
	dir := filepath.Join(home, ".config", "stai")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "[global]\nlang = \"zh-CN\"\n"
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func startNamedSleep(t *testing.T, name string) int {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, name)
	data, err := os.ReadFile("/bin/sleep")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(path, "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pid := cmd.Process.Pid
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if pgrepMatchesPID(t, name, pid) {
			return pid
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("process %s (pid %d) did not show up in pgrep -x", name, pid)
	return 0
}

func pgrepMatchesPID(t *testing.T, name string, pid int) bool {
	t.Helper()
	code, out := runPgrep(t, name)
	if code != 0 {
		return false
	}
	want := strconv.Itoa(pid)
	for _, line := range strings.Fields(out) {
		if line == want {
			return true
		}
	}
	return false
}

func runPgrep(t *testing.T, name string) (int, string) {
	t.Helper()
	cmd := exec.Command("pgrep", "-x", name)
	out, err := cmd.Output()
	if err == nil {
		return 0, string(out)
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), string(out)
	}
	t.Fatal(err)
	return -1, ""
}

type stdoutCapture struct {
	buf  bytes.Buffer
	prev *os.File
	w    *os.File
	once sync.Once
	done chan struct{}
}

func pipeStdout(t *testing.T) *stdoutCapture {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cap := &stdoutCapture{prev: os.Stdout, w: w, done: make(chan struct{})}
	os.Stdout = w
	go func() {
		_, _ = io.Copy(&cap.buf, r)
		close(cap.done)
	}()
	t.Cleanup(func() {
		_ = cap.String()
		_ = r.Close()
	})
	return cap
}

func (c *stdoutCapture) String() string {
	c.once.Do(func() {
		if c.prev != nil {
			os.Stdout = c.prev
			c.prev = nil
		}
		_ = c.w.Close()
		<-c.done
	})
	return c.buf.String()
}
