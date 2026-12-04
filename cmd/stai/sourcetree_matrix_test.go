package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

type actionMatrixFixture struct {
	ID      string `json:"id"`
	Version string `json:"sourcetree_version"`
	Actions []struct {
		Caption        string `json:"caption"`
		Params         string `json:"params"`
		FileAction     bool   `json:"fileAction"`
		LogAction      bool   `json:"logAction"`
		RepoAction     bool   `json:"repoAction"`
		SeparateWindow bool   `json:"separateWindow"`
		ShowFullOutput bool   `json:"showFullOutput"`
		Shortcut       string `json:"shortcut"`
	} `json:"actions"`
}

type showFullOutputFixture struct {
	ID      string          `json:"id"`
	Version string          `json:"sourcetree_version"`
	Actions map[string]bool `json:"actions"`
}

type doctorMatrixFixture struct {
	ID             string   `json:"id"`
	ExpectOK       bool     `json:"expect_ok"`
	ExpectContains []string `json:"expect_contains"`
}

func TestAC4_InstallContextMatrixAndBoolTypes(t *testing.T) {
	var fx actionMatrixFixture
	readJSONFixture(t, "install-context-matrix", &fx)
	if fx.ID != "install-context-matrix" {
		t.Fatalf("fixture id = %q", fx.ID)
	}

	actions := sourceTreeActions(config.Default().SourceTree)
	if len(actions) != len(fx.Actions) {
		t.Fatalf("got %d actions, want %d", len(actions), len(fx.Actions))
	}
	for i, a := range actions {
		w := fx.Actions[i]
		if a.Caption != w.Caption || a.Params != w.Params ||
			a.FileAction != w.FileAction || a.LogAction != w.LogAction ||
			a.RepoAction != w.RepoAction || a.SeparateWindow != w.SeparateWindow ||
			a.ShowFullOutput != w.ShowFullOutput || a.Display != w.Shortcut {
			t.Fatalf("action[%d] = %+v, want %+v", i, a, w)
		}
		if strings.Contains(a.Params, "$SHA") != a.LogAction {
			t.Fatalf("action %q logAction=%v must match $SHA presence in params %q", a.Caption, a.LogAction, a.Params)
		}
		if a.SeparateWindow {
			t.Fatalf("action %q must keep separateWindow=false", a.Caption)
		}
	}

	if runtime.GOOS != "darwin" {
		return
	}

	// Round-trip through the real JXA NSKeyedArchiver writer and CoreFoundation
	// boolean type inspector on an isolated temporary plist file.
	tmpPlist := filepath.Join(t.TempDir(), "actions.plist")
	exe := "/usr/local/bin/stai-test-bin"
	if err := installSourceTreeActionsAt(exe, actions, tmpPlist); err != nil {
		t.Fatalf("installSourceTreeActionsAt: %v", err)
	}
	inspected, err := inspectSourceTreeActionsAt(tmpPlist, exe)
	if err != nil {
		t.Fatalf("inspectSourceTreeActionsAt: %v", err)
	}
	if len(inspected) != len(actions) {
		t.Fatalf("inspected %d actions, want %d", len(inspected), len(actions))
	}
	for i, got := range inspected {
		w := actions[i]
		for name, pair := range map[string]struct {
			f    plistBoolField
			want bool
		}{
			"fileAction":     {got.FileAction, w.FileAction},
			"logAction":      {got.LogAction, w.LogAction},
			"repoAction":     {got.RepoAction, w.RepoAction},
			"separateWindow": {got.SeparateWindow, w.SeparateWindow},
			"showFullOutput": {got.ShowFullOutput, w.ShowFullOutput},
		} {
			if !pair.f.Present || !pair.f.IsBool || pair.f.Value != pair.want {
				t.Fatalf("%s.%s = %+v, want present=true isBool=true value=%v", got.Name, name, pair.f, pair.want)
			}
		}
	}
	if mismatches := checkSourceTreeActionMatrix(inspected, actions); len(mismatches) != 0 {
		t.Fatalf("unexpected matrix mismatches after fresh install: %v", mismatches)
	}

	// Re-installing with a resolved binary path over entries previously
	// registered via a symlink path must replace same-caption entries instead
	// of leaving duplicates.
	resolvedExe := "/Users/example/src/stai/stai"
	if err := installSourceTreeActionsAt(resolvedExe, actions, tmpPlist); err != nil {
		t.Fatalf("reinstall with resolved path: %v", err)
	}
	oldInspected, err := inspectSourceTreeActionsAt(tmpPlist, exe)
	if err != nil {
		t.Fatalf("inspect old target: %v", err)
	}
	if len(oldInspected) != 0 {
		t.Fatalf("expected 0 stale entries for old target %q, got %d", exe, len(oldInspected))
	}
	newInspected, err := inspectSourceTreeActionsAt(tmpPlist, resolvedExe)
	if err != nil {
		t.Fatalf("inspect new target: %v", err)
	}
	if len(newInspected) != len(actions) {
		t.Fatalf("expected %d entries for new target, got %d", len(actions), len(newInspected))
	}
}

func TestAC5_ShowFullOutputFixture(t *testing.T) {
	var fx showFullOutputFixture
	readJSONFixture(t, "actions-show-full-output", &fx)
	if fx.ID != "actions-show-full-output" {
		t.Fatalf("fixture id = %q", fx.ID)
	}
	got := map[string]bool{}
	for _, a := range sourceTreeActions(config.Default().SourceTree) {
		got[a.Params] = a.ShowFullOutput
	}
	if len(got) != len(fx.Actions) {
		t.Fatalf("got %d actions, want %d", len(got), len(fx.Actions))
	}
	for params, want := range fx.Actions {
		if got[params] != want {
			t.Fatalf("showFullOutput %q = %v, want %v", params, got[params], want)
		}
	}
}

func TestAC4_ExplainSingleFileMessages(t *testing.T) {
	cases := []struct {
		lang string
		args []string
		want string
	}{
		{"zh-CN", []string{"-file="}, "一次只选一个文件"},
		{"zh-CN", []string{"-file=a.go", "b.go", "-repo=/tmp"}, "一次只选一个文件"},
		{"en", []string{"-file="}, "one file at a time"},
		{"en", []string{"-file=a.go", "b.go", "-repo=/tmp"}, "one file at a time"},
	}
	for _, tc := range cases {
		t.Run(tc.lang+"/"+strings.Join(tc.args, "_"), func(t *testing.T) {
			prev := i18n.Current()
			i18n.SetLang(tc.lang)
			t.Cleanup(func() { i18n.SetLang(prev) })

			stderr := pipeStderr(t)
			code := runExit(func() { cmdExplain(tc.args) })
			if code != 2 {
				t.Fatalf("exit = %d, want 2\nstderr: %s", code, stderr.String())
			}
			if !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("stderr = %q, want substring %q", stderr.String(), tc.want)
			}
		})
	}
}

func TestAC7_DoctorMatrixOKAndMismatch(t *testing.T) {
	runCase := func(t *testing.T, fixtureID string, actual []inspectedAction) {
		t.Helper()
		var fx doctorMatrixFixture
		readJSONFixture(t, fixtureID, &fx)
		if fx.ID != fixtureID {
			t.Fatalf("fixture id = %q", fx.ID)
		}

		repo := initRepo(t)
		home := isolateHome(t)
		writeGlobalConfig(t, home)
		t.Setenv("STAI_BASE_URL", "http://127.0.0.1:1")
		chdir(t, repo)

		restorePgrep := pgrepExact
		pgrepExact = func(string) (bool, error) { return false, nil }
		t.Cleanup(func() { pgrepExact = restorePgrep })

		restoreCount := countSourceTreeActionsFn
		countSourceTreeActionsFn = func(string, ...string) (int, error) { return len(actual), nil }
		t.Cleanup(func() { countSourceTreeActionsFn = restoreCount })

		restoreInspect := inspectSourceTreeActionsFn
		inspectSourceTreeActionsFn = func(string, ...string) ([]inspectedAction, error) { return actual, nil }
		t.Cleanup(func() { inspectSourceTreeActionsFn = restoreInspect })

		out := pipeStdout(t)
		code := runExit(func() { cmdDoctor(nil) })
		if code != 0 {
			t.Fatalf("doctor exit = %d\n%s", code, out.String())
		}
		got := out.String()
		for _, want := range fx.ExpectContains {
			if !strings.Contains(got, want) {
				t.Fatalf("doctor output missing %q\nfull output:\n%s", want, got)
			}
		}
		if fx.ExpectOK && strings.Contains(got, "矩阵不一致") {
			t.Fatalf("doctor-matrix-ok reported mismatch:\n%s", got)
		}
		if !fx.ExpectOK && strings.Contains(got, i18n.T("doctor_actions_matrix_ok")) {
			t.Fatalf("doctor-matrix-mismatch reported ok:\n%s", got)
		}
	}

	makeOK := func() []inspectedAction {
		actions := sourceTreeActions(config.Default().SourceTree)
		out := make([]inspectedAction, 0, len(actions))
		for _, a := range actions {
			out = append(out, inspectedAction{
				Name:           a.Caption,
				Params:         a.Params,
				FileAction:     plistBoolField{Present: true, IsBool: true, Value: a.FileAction},
				LogAction:      plistBoolField{Present: true, IsBool: true, Value: a.LogAction},
				RepoAction:     plistBoolField{Present: true, IsBool: true, Value: a.RepoAction},
				SeparateWindow: plistBoolField{Present: true, IsBool: true, Value: a.SeparateWindow},
				ShowFullOutput: plistBoolField{Present: true, IsBool: true, Value: a.ShowFullOutput},
			})
		}
		return out
	}

	t.Run("doctor-matrix-ok", func(t *testing.T) {
		runCase(t, "doctor-matrix-ok", makeOK())
	})

	t.Run("doctor-matrix-mismatch", func(t *testing.T) {
		broken := makeOK()
		for i := range broken {
			if broken[i].Params == "pr $REPO" {
				broken[i].ShowFullOutput.Value = false
			}
			if broken[i].Params == "gen $REPO" {
				broken[i].RepoAction = plistBoolField{Present: true, IsBool: false, Value: false}
			}
		}
		runCase(t, "doctor-matrix-mismatch", broken)
	})

	t.Run("doctor-scope-english", func(t *testing.T) {
		repo := initRepo(t)
		home := isolateHome(t)
		if err := os.MkdirAll(filepath.Join(home, ".config", "stai"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, ".config", "stai", "config.toml"), []byte("[global]\nlang = \"en\"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("STAI_BASE_URL", "http://127.0.0.1:1")
		chdir(t, repo)

		restorePgrep := pgrepExact
		pgrepExact = func(string) (bool, error) { return false, nil }
		t.Cleanup(func() { pgrepExact = restorePgrep })

		restoreCount := countSourceTreeActionsFn
		countSourceTreeActionsFn = func(string, ...string) (int, error) { return 0, nil }
		t.Cleanup(func() { countSourceTreeActionsFn = restoreCount })

		out := pipeStdout(t)
		code := runExit(func() { cmdDoctor(nil) })
		if code != 0 {
			t.Fatalf("doctor exit = %d", code)
		}
		if !strings.Contains(out.String(), "custom actions are global") || !strings.Contains(out.String(), "each repository") {
			t.Fatalf("english doctor missing scope note:\n%s", out.String())
		}
	})
}
