package git

import (
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// RepoSnapshot captures a compact, read-only view of a git repository's live
// state for interactive chat grounding and status-bar rendering.
type RepoSnapshot struct {
	Root      string
	Name      string
	Branch    string
	Upstream  string
	Ahead     int
	Behind    int
	Dirty     bool
	Status    string
	RecentLog string
	Branches  string
	Stashes   string
	Reflog    string
}

// CollectRepoSnapshot verifies repoDir is inside a git repository and gathers
// its current branch, status, recent commits, branches, stashes, and reflog.
func CollectRepoSnapshot(repoDir string) (RepoSnapshot, error) {
	root, err := RepoRootAt(repoDir)
	if err != nil {
		return RepoSnapshot{}, err
	}
	snap := RepoSnapshot{
		Root: root,
		Name: filepath.Base(root),
	}

	// Current branch (or detached HEAD short SHA).
	if b, err := runDir(root, "symbolic-ref", "--quiet", "--short", "HEAD"); err == nil {
		snap.Branch = strings.TrimSpace(string(b))
	} else if b, err := runDir(root, "rev-parse", "--short", "HEAD"); err == nil {
		snap.Branch = "HEAD@" + strings.TrimSpace(string(b))
	} else {
		snap.Branch = "(unborn)"
	}

	// Upstream & ahead/behind counts (best-effort: local-only branches have none).
	if up, err := runDir(root, "rev-parse", "--abbrev-ref", "--symbolic-full-name", "@{u}"); err == nil {
		snap.Upstream = strings.TrimSpace(string(up))
		if ab, err := runDir(root, "rev-list", "--left-right", "--count", "HEAD...@{u}"); err == nil {
			fields := strings.Fields(string(ab))
			if len(fields) == 2 {
				snap.Ahead, _ = strconv.Atoi(fields[0])
				snap.Behind, _ = strconv.Atoi(fields[1])
			}
		}
	}

	// Working tree status (capped to 50 lines so huge repos stay compact).
	if st, err := runDir(root, "status", "--short"); err == nil {
		s := strings.TrimRight(string(st), "\n")
		if s != "" {
			snap.Dirty = true
			snap.Status = capLines(s, 50)
		}
	}

	if lg, err := runDir(root, "log", "-n", "20", "--oneline", "--decorate"); err == nil {
		snap.RecentLog = strings.TrimSpace(string(lg))
	}
	if br, err := runDir(root, "branch", "--list", "--format=%(HEAD) %(refname:short)"); err == nil {
		snap.Branches = capLines(strings.TrimSpace(string(br)), 30)
	}
	if sh, err := runDir(root, "stash", "list", "-n", "10"); err == nil {
		snap.Stashes = strings.TrimSpace(string(sh))
	}
	if rl, err := runDir(root, "reflog", "-n", "10", "--format=%h %gd %gs"); err == nil {
		snap.Reflog = strings.TrimSpace(string(rl))
	}
	return snap, nil
}

// Badge returns a compact status-bar label such as "main* ↑2 ↓1".
func (s RepoSnapshot) Badge() string {
	b := s.Branch
	if b == "" {
		b = "?"
	}
	if s.Dirty {
		b += "*"
	}
	var parts []string
	parts = append(parts, b)
	if s.Ahead > 0 {
		parts = append(parts, fmt.Sprintf("↑%d", s.Ahead))
	}
	if s.Behind > 0 {
		parts = append(parts, fmt.Sprintf("↓%d", s.Behind))
	}
	return strings.Join(parts, " ")
}

// FormatForPrompt renders the snapshot as a compact text block bounded to maxBytes.
func (s RepoSnapshot) FormatForPrompt(maxBytes int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Repository: %s (%s)\n", s.Name, s.Root)
	fmt.Fprintf(&b, "Branch: %s", s.Branch)
	if s.Upstream != "" {
		fmt.Fprintf(&b, " (upstream: %s, ahead: %d, behind: %d)", s.Upstream, s.Ahead, s.Behind)
	}
	b.WriteByte('\n')

	if s.Status != "" {
		b.WriteString("\nWorking tree status (git status --short):\n")
		b.WriteString(s.Status)
		b.WriteByte('\n')
	} else {
		b.WriteString("\nWorking tree status: clean\n")
	}

	if s.RecentLog != "" {
		b.WriteString("\nRecent commits (git log -n 20 --oneline --decorate):\n")
		b.WriteString(s.RecentLog)
		b.WriteByte('\n')
	}
	if s.Branches != "" {
		b.WriteString("\nLocal branches:\n")
		b.WriteString(s.Branches)
		b.WriteByte('\n')
	}
	if s.Stashes != "" {
		b.WriteString("\nStashes:\n")
		b.WriteString(s.Stashes)
		b.WriteByte('\n')
	}
	if s.Reflog != "" {
		b.WriteString("\nRecent reflog (git reflog -n 10):\n")
		b.WriteString(s.Reflog)
		b.WriteByte('\n')
	}

	out := b.String()
	if maxBytes > 0 && len(out) > maxBytes {
		cut := maxBytes
		for cut > 0 && (out[cut]&0xC0) == 0x80 {
			cut--
		}
		out = out[:cut] + "\n...(snapshot truncated)"
	}
	return out
}

func runDir(dir string, args ...string) ([]byte, error) {
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	return runGit(args...)
}

func capLines(s string, maxLines int) string {
	lines := strings.Split(s, "\n")
	if len(lines) <= maxLines {
		return s
	}
	return strings.Join(lines[:maxLines], "\n") + fmt.Sprintf("\n...(+%d more lines)", len(lines)-maxLines)
}
