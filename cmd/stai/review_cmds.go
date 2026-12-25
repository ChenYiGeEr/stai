package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ChenYiGeEr/stai/internal/ai"
	"github.com/ChenYiGeEr/stai/internal/applyfixes"
	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/git"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// cmdReview implements "stai review": AI review of the staged diff (M2).
// Advisory by default; -strict (or review.strict in the config) makes it
// exit non-zero when a high-severity finding is present. The report goes to
// stdout; when triggered from SourceTree (stdout discarded) a notification
// carries either the full report (few findings) or a summary plus the
// report-file path.
func cmdReview(args []string) {
	runReviewCommand("review", args, false)
}

// cmdReviewBranch implements "stai review-branch": AI review of the branch
// diff against pre_push.base_ref (M3-B). Advisory by default; -strict makes
// it exit non-zero on high-severity findings.
func cmdReviewBranch(args []string) {
	runReviewCommand("review-branch", args, true)
}

func runReviewCommand(command string, args []string, isBranch bool) {
	strictHelp := "exit non-zero on high-severity findings (pre-commit mode)"
	if isBranch {
		strictHelp = "exit non-zero on high-severity findings"
	}
	fs := flag.NewFlagSet(command, flag.ExitOnError)
	strictFlag := fs.Bool("strict", false, strictHelp)
	noColorFlag := fs.Bool("no-color", false, "disable ANSI colors in output")
	noCacheFlag := fs.Bool("no-cache", false, "bypass the local review cache")
	noValidateFlag := fs.Bool("no-validate-locations", false, "skip file/line validation of findings")
	formatFlag := fs.String("format", "text", "output format: text or json")
	outputFlag := fs.String("output", "", "write output to file instead of stdout (json format only)")
	resumeFlag := fs.String("resume", "", "resume an interrupted review by session id")
	statsFlag := fs.Bool("stats", false, "print token usage and elapsed time to stderr")
	var revFlag *string
	if !isBranch {
		revFlag = fs.String("rev", "", "review a historical commit or commit range (e.g. HEAD~1 or main..HEAD)")
	}
	fs.Parse(args)
	if *formatFlag != "text" && *formatFlag != "json" {
		fatal(fmt.Errorf("invalid -format %q (want text or json)", *formatFlag))
	}
	rev := ""
	if revFlag != nil {
		rev = strings.TrimSpace(*revFlag)
		if strings.HasPrefix(rev, "-") {
			fatal(fmt.Errorf("invalid -rev %q: must not start with '-'", rev))
		}
	}

	repoDir, err := resolveRepoDir(fs.Arg(0))
	fatal(err)

	cfg := loadConfigForDir(repoDir)

	reviewBaseURL, _, reviewModel, reviewTemperature := reviewProvider(cfg)
	var diff []byte
	var rawCheck func() ([]byte, error)
	if isBranch {
		baseRef := cfg.PrePush.BaseRef
		logf("review-branch start args=%q model=%s base_url=%s base=%s temperature=%v", args, reviewModel, reviewBaseURL, baseRef, reviewTemperature)
		diff, err = git.BranchDiffDirExclude(repoDir, baseRef, cfg.Global.IgnorePatterns)
		rawCheck = func() ([]byte, error) { return git.BranchDiffDir(repoDir, baseRef) }
	} else if rev != "" {
		logf("review rev=%q start args=%q model=%s base_url=%s temperature=%v", rev, args, reviewModel, reviewBaseURL, reviewTemperature)
		diff, err = git.RevDiffDirExclude(repoDir, rev, cfg.Global.IgnorePatterns)
		rawCheck = func() ([]byte, error) { return git.RevDiffDirExclude(repoDir, rev, nil) }
	} else {
		logf("review start args=%q model=%s base_url=%s temperature=%v", args, reviewModel, reviewBaseURL, reviewTemperature)
		diff, err = git.StagedDiffDirExclude(repoDir, cfg.Global.IgnorePatterns)
		rawCheck = func() ([]byte, error) { return git.StagedDiffDir(repoDir) }
	}
	fatal(err)
	if len(bytes.TrimSpace(diff)) == 0 {
		if len(cfg.Global.IgnorePatterns) > 0 {
			if rawDiff, rerr := rawCheck(); rerr == nil && len(bytes.TrimSpace(rawDiff)) > 0 {
				if rev == "" {
					syncReviewManifest(cfg, repoDir, command, nil, nil)
				}
				if code := presentReviewResult(cfg, repoDir, nil, nil, *formatFlag, *outputFlag, *noColorFlag, command); code != 0 {
					exitFunc(code)
				}
				return
			}
		}
		if isBranch {
			fmt.Fprintf(os.Stderr, i18n.T("ahead_none")+"\n", cfg.PrePush.BaseRef)
			return
		}
		if rev != "" {
			fmt.Fprintf(os.Stderr, "stai: "+i18n.T("rev_empty")+"\n", rev)
			exitFunc(2)
			return
		}
		fmt.Fprintln(os.Stderr, "stai: "+i18n.T("staged_empty"))
		exitFunc(2)
		return
	}

	ctx, cancel := signalContext(0)
	defer cancel()
	var onProgress func(completed, total int)
	var showedProgress bool
	if *formatFlag == "text" && isTerminal(os.Stderr.Fd()) {
		onProgress = func(completed, total int) {
			showedProgress = true
			fmt.Fprintf(os.Stderr, "\r\033[K%s", i18n.T("review_progress", completed, total))
		}
	}
	started := time.Now()
	snapshotKind, snapshotRev := reviewSnapshotForCommand(isBranch, rev)
	findings, usage, err := generateReviewDetailed(ctx, cfg, repoDir, diff, *noCacheFlag, *noValidateFlag, *resumeFlag, cfg.Review.Agent, snapshotKind, snapshotRev, onProgress)
	if showedProgress {
		fmt.Fprint(os.Stderr, "\r\033[K")
	}
	if *statsFlag {
		fmt.Fprintf(os.Stderr, "stai: stats requests=%d tokens=%d (prompt=%d, completion=%d) elapsed=%s\n",
			usage.Requests, usage.TotalTokens, usage.PromptTokens, usage.CompletionTokens, time.Since(started).Round(time.Millisecond))
	}
	if rev == "" {
		syncReviewManifest(cfg, repoDir, command, diff, findings)
	}
	if code := presentReviewResult(cfg, repoDir, findings, err, *formatFlag, *outputFlag, *noColorFlag, command); code != 0 {
		exitFunc(code)
		return
	}

	strictEnabled := *strictFlag || cfg.Review.Strict
	if isBranch {
		strictEnabled = *strictFlag || cfg.PrePush.Strict
	}
	if strictEnabled && ai.HasHigh(findings) {
		if isBranch {
			logf("review-branch blocked push (strict, high severity)")
		} else {
			logf("review blocked commit (strict, high severity)")
		}
		exitFunc(1)
		return
	}
}

func presentReviewResult(cfg config.Config, repoDir string, findings []ai.Finding, err error, format, output string, noColor bool, command string) int {
	if format == "json" {
		return presentReviewJSON(findings, err, output, command)
	}
	return presentReview(cfg, repoDir, findings, err, noColor, command)
}

// reviewProvider resolves the effective endpoint for review: the review.*
// config overrides win over the global [provider], so review can use a
// stronger model while gen stays on a fast one.
func reviewProvider(cfg config.Config) (baseURL, apiKey, model string, temperature float64) {
	baseURL, apiKey, model = cfg.Provider.BaseURL, cfg.Provider.APIKey, cfg.Provider.Model
	temperature = cfg.Provider.Temperature
	if cfg.Review.BaseURL != "" {
		baseURL = cfg.Review.BaseURL
	}
	if cfg.Review.APIKey != "" {
		apiKey = cfg.Review.APIKey
	}
	if cfg.Review.Model != "" {
		model = cfg.Review.Model
	}
	if cfg.Review.Temperature != nil {
		temperature = *cfg.Review.Temperature
	}
	return baseURL, apiKey, model, temperature
}

// generateReview asks the configured model to review diff. Both the review
// command and the pre-commit hook use it so provider wiring lives in one place.
func generateReview(ctx context.Context, cfg config.Config, repoDir string, diff []byte, noCache, noValidateLocations bool, resumeID string) ([]ai.Finding, error) {
	// Hooks stay on the single-shot path even when review.agent is true.
	findings, _, err := generateReviewDetailed(ctx, cfg, repoDir, diff, noCache, noValidateLocations, resumeID, false, "", "", nil)
	return findings, err
}

func reviewSnapshotForCommand(isBranch bool, rev string) (kind, snapshotRev string) {
	if isBranch {
		return "head", ""
	}
	if rev != "" {
		resolved, err := git.ResolveReviewTreeRev(rev)
		if err != nil {
			return "rev", rev
		}
		return "rev", resolved
	}
	return "index", ""
}

func generateReviewDetailed(ctx context.Context, cfg config.Config, repoDir string, diff []byte, noCache, noValidateLocations bool, resumeID string, agent bool, snapshotKind, snapshotRev string, onProgress func(completed, total int)) ([]ai.Finding, ai.TokenUsage, error) {
	client := newReviewAIClient(cfg)

	repoRoot := ""
	if root, err := git.RepoRootAt(repoDir); err == nil {
		repoRoot = root
	}

	cachePath := ""
	if cfg.Review.Cache && repoRoot != "" {
		var err error
		cachePath, err = ai.ReviewCachePath(repoRoot)
		if err != nil {
			logf("review cache disabled: %v", err)
			cachePath = ""
		}
	}

	sessionPath := ""
	if repoRoot != "" {
		if sp, serr := ai.ReviewSessionPath(repoRoot); serr == nil {
			sessionPath = sp
		} else {
			logf("review sessions disabled: %v", serr)
		}
	}

	findings, err := client.GenerateReview(ctx, ai.ReviewParams{
		Diff:              diff,
		MaxChars:          cfg.Commit.MaxDiffChars,
		Retries:           cfg.Commit.Retries,
		GroupMaxLines:     cfg.Review.GroupMaxLines,
		Concurrency:       cfg.Review.Concurrency,
		Timeout:           cfg.Provider.TimeoutSec,
		Rules:             cfg.Review.Rules,
		RuleSets:          cfg.Review.RuleSets,
		Bundle:            cfg.Review.Bundle,
		SuggestFixes:      cfg.Review.SuggestFixes,
		Strict:            cfg.Review.Strict,
		Deterministic:     cfg.Review.Deterministic,
		Seed:              cfg.Review.Seed,
		Cache:             cfg.Review.Cache,
		NoCache:           noCache,
		SessionPath:       sessionPath,
		ResumeID:          resumeID,
		ValidateLocations: cfg.Review.ValidateLocations && !noValidateLocations,
		CachePath:         cachePath,
		RepoRoot:          repoRoot,
		Logf:              logf,
		OnProgress:        onProgress,
		Agent:             agent && snapshotKind != "" && repoRoot != "",
		MaxToolRounds:     cfg.Review.MaxToolRounds,
		SnapshotKind:      snapshotKind,
		SnapshotRev:       snapshotRev,
	})
	return findings, client.Usage(), err
}

var severityColor = map[string]string{
	"high":   "\033[31m", // red
	"medium": "\033[33m", // yellow
	"low":    "\033[36m", // cyan
	"":       "\033[90m", // gray for advisory
}

const colorReset = "\033[0m"

// renderFindings formats findings as a readable report; empty means OK.
// When color is true, severity labels get ANSI color codes (suitable for
// terminal and SourceTree's full-output window). includeFixes controls whether
// SuggestedFix lines are printed (yes for stdout/report, no for notifications).
// Patch previews are not included. Hooks use this form so their existing
// report text does not grow a diff.
func renderFindings(findings []ai.Finding, color, includeFixes bool) string {
	return renderFindingsMode(findings, color, includeFixes, false)
}

// renderReviewReport is the stdout and report-file form. When showPatches is
// set, a parsed unified diff is printed under the one-line suggestion.
func renderReviewReport(findings []ai.Finding, color, showPatches bool) string {
	return renderFindingsMode(findings, color, true, showPatches)
}

func renderFindingsMode(findings []ai.Finding, color, includeFixes, showPatches bool) string {
	if len(findings) == 0 {
		return i18n.T("review_ok") + "\n"
	}
	var b strings.Builder
	for _, f := range findings {
		sev := strings.ToUpper(f.Severity)
		if sev == "" {
			sev = "?"
		}
		prefix := fmt.Sprintf("[%s]", sev)
		if color {
			if c := severityColor[strings.ToLower(f.Severity)]; c != "" {
				prefix = c + prefix + colorReset
			}
		}
		if f.Location != "" {
			fmt.Fprintf(&b, "%s %s - %s\n", prefix, f.Location, f.Message)
		} else {
			fmt.Fprintf(&b, "%s %s\n", prefix, f.Message)
		}
		if includeFixes && f.SuggestedFix != "" {
			fmt.Fprintf(&b, "  %s%s\n", i18n.T("review_fix_label"), f.SuggestedFix)
		}
		if showPatches && strings.TrimSpace(f.Patch) != "" {
			fmt.Fprintf(&b, "  %s\n", i18n.T("review_patch_preview"))
			for _, line := range strings.Split(strings.TrimRight(f.Patch, "\n"), "\n") {
				fmt.Fprintf(&b, "  %s\n", line)
			}
		}
	}
	return b.String()
}

func adoptableCount(findings []ai.Finding) int {
	n := 0
	for _, f := range findings {
		if strings.TrimSpace(f.Patch) != "" {
			n++
		}
	}
	return n
}

func adoptableLine(findings []ai.Finding) string {
	return i18n.T("review_adoptable_count", adoptableCount(findings))
}

// severitySummary counts findings per severity level.
func severitySummary(findings []ai.Finding) string {
	var high, medium, low, other int
	for _, f := range findings {
		sev := strings.ToLower(f.Severity)
		switch sev {
		case "high":
			high++
		case "medium":
			medium++
		case "low":
			low++
		default:
			other++
		}
	}
	return fmt.Sprintf(i18n.T("review_summary"), high, medium, low, other)
}

// presentReview renders the review report to stdout, sends the notification,
// and returns the desired exit code. If err is non-nil but partial findings
// were returned, the partial results are shown with an incomplete warning and
// the function returns 1.
func presentReview(cfg config.Config, repoDir string, findings []ai.Finding, err error, noColor bool, command string) int {
	if err != nil && len(findings) == 0 {
		logf("%s error: %v", command, err)
		fmt.Fprintf(os.Stderr, "stai: %v\n", err)
		return 1
	}

	incomplete := err != nil
	var b strings.Builder
	if incomplete {
		fmt.Fprintln(&b, yellowText(i18n.T("review_incomplete_header"), !noColor))
	}
	b.WriteString(renderReviewReport(findings, !noColor, cfg.Review.SuggestFixes))
	if cfg.Review.SuggestFixes && len(findings) > 0 {
		fmt.Fprintln(&b, adoptableLine(findings))
	}
	if incomplete {
		fmt.Fprintln(&b, yellowText(fmt.Sprintf(i18n.T("review_incomplete_footer"), err), !noColor))
	}
	fmt.Print(b.String())

	// Notifications must stay plain-text and concise. They never include a
	// patch diff. The adoptable count is a number only.
	plainReport := renderFindings(findings, false, false)
	notifBody := plainReport
	subtitle := i18n.T("review_subtitle_done")
	if incomplete || len(findings) > cfg.Review.NotifyMaxFindings {
		if path, werr := writeReportFile(cfg, repoDir, findings); werr == nil {
			notifBody = fmt.Sprintf(i18n.T("review_report_notice"), path, severitySummary(findings))
			if incomplete {
				subtitle = i18n.T("review_subtitle_incomplete")
			} else {
				subtitle = i18n.T("review_subtitle_file")
			}
		} else {
			logf("%s report file write failed: %v", command, werr)
			notifBody = severitySummary(findings)
			if incomplete {
				subtitle = i18n.T("review_subtitle_incomplete")
			}
		}
	}
	if incomplete {
		notifBody = i18n.T("review_incomplete_header") + "\n" + notifBody
	}
	if cfg.Review.SuggestFixes && len(findings) > 0 {
		notifBody = notifBody + "\n" + adoptableLine(findings)
	}
	notifyFn(cfg.Notify.Title, subtitle, notifBody)

	if incomplete {
		logf("%s incomplete findings=%d high=%v error=%v", command, len(findings), ai.HasHigh(findings), err)
		return 1
	}
	logf("%s done findings=%d high=%v", command, len(findings), ai.HasHigh(findings))
	return 0
}

// yellowText returns s in yellow when color is enabled, otherwise plain s.
func yellowText(s string, enabled bool) string {
	if enabled {
		return "\033[33m" + s + "\033[0m"
	}
	return s
}

// reviewJSONFinding is the machine-readable form of one finding. It mirrors
// ai.Finding but with stable JSON tags so the output schema does not drift
// with Go field renames.
type reviewJSONFinding struct {
	Severity     string `json:"severity"`
	Location     string `json:"location,omitempty"`
	Message      string `json:"message"`
	SuggestedFix string `json:"suggested_fix,omitempty"`
	Patch        string `json:"patch,omitempty"`
}

// reviewJSONOutput is the top-level JSON result of a review run.
type reviewJSONOutput struct {
	Complete bool                `json:"complete"`
	Error    string              `json:"error,omitempty"`
	Findings []reviewJSONFinding `json:"findings"`
}

// buildReviewJSONOutput mirrors presentReviewJSON's schema without I/O so
// both the CLI and the MCP server share one shape.
func buildReviewJSONOutput(findings []ai.Finding, err error) reviewJSONOutput {
	out := reviewJSONOutput{Complete: err == nil, Findings: make([]reviewJSONFinding, 0, len(findings))}
	if err != nil {
		out.Error = err.Error()
	}
	for _, f := range findings {
		out.Findings = append(out.Findings, reviewJSONFinding{
			Severity:     f.Severity,
			Location:     f.Location,
			Message:      f.Message,
			SuggestedFix: f.SuggestedFix,
			Patch:        f.Patch,
		})
	}
	return out
}

// presentReviewJSON renders findings as JSON. When output is non-empty the
// JSON is written to that file and a one-line human summary goes to stdout;
// otherwise the JSON goes to stdout and nothing else is printed.
// Notifications and the markdown report file are skipped in JSON mode.
func presentReviewJSON(findings []ai.Finding, err error, output, command string) int {
	out := buildReviewJSONOutput(findings, err)
	data, e := json.MarshalIndent(out, "", "  ")
	if e != nil {
		fmt.Fprintf(os.Stderr, "stai: %v\n", e)
		return 1
	}
	if output != "" {
		if err := os.WriteFile(output, append(data, '\n'), 0o644); err != nil {
			fmt.Fprintf(os.Stderr, "stai: %v\n", err)
			return 1
		}
		fmt.Printf(i18n.T("review_json_saved")+"\n", output)
	} else {
		fmt.Println(string(data))
	}
	logf("%s json output complete=%v findings=%d", command, out.Complete, len(findings))
	if !out.Complete {
		return 1
	}
	return 0
}

// writeReportFile saves the full report under the repo (default
// .git/stai-review.md, configurable via review.report_path) and returns the
// written path.
func writeReportFile(cfg config.Config, repoDir string, findings []ai.Finding) (string, error) {
	path := cfg.Review.ReportPath
	if !filepath.IsAbs(path) {
		path = filepath.Join(repoDir, path)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	body := renderReviewReport(findings, false, cfg.Review.SuggestFixes)
	if cfg.Review.SuggestFixes && len(findings) > 0 {
		body += adoptableLine(findings) + "\n"
	}
	content := fmt.Sprintf(i18n.T("review_report_title")+"%s\n%s\n",
		time.Now().Format("2006-01-02 15:04:05"), body)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// syncReviewManifest writes .git/stai-review-fixes.json when this run parsed
// at least one adoptable unified diff, and removes a leftover file otherwise.
// suggest_fixes off never leaves a manifest behind. The review still only
// reports: nothing here is applied to the worktree or the index.
func syncReviewManifest(cfg config.Config, repoDir, command string, diff []byte, findings []ai.Finding) {
	if command != "review" && command != applyfixes.SourceReviewBranch {
		return
	}
	if !cfg.Review.SuggestFixes {
		if err := applyfixes.ClearManifest(repoDir); err != nil {
			logf("%s manifest clear: %v", command, err)
		}
		return
	}
	entries := make([]applyfixes.Entry, 0)
	for _, f := range findings {
		if strings.TrimSpace(f.Patch) == "" || !applyfixes.IsUnifiedDiff(f.Patch) {
			continue
		}
		patch := f.Patch
		if !strings.HasSuffix(patch, "\n") {
			patch += "\n"
		}
		entries = append(entries, applyfixes.Entry{
			Patch:        patch,
			Location:     f.Location,
			Message:      f.Message,
			SuggestedFix: f.SuggestedFix,
		})
	}
	if len(entries) == 0 {
		if err := applyfixes.ClearManifest(repoDir); err != nil {
			logf("%s manifest clear: %v", command, err)
		}
		return
	}
	err := applyfixes.WriteManifest(repoDir, applyfixes.Manifest{
		Version: 1,
		Source:  command,
		Files:   applyfixes.DiffFiles(string(diff)),
		Entries: entries,
	})
	if err != nil {
		logf("%s manifest write: %v", command, err)
	}
}
