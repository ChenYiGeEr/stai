package ai

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/i18n"
	"github.com/ChenYiGeEr/stai/internal/redact"
)

// Finding is one issue the model found in the staged diff.
type Finding struct {
	Severity     string // "high", "medium", "low" — "" means an unparsed advisory line
	Location     string // e.g. "internal/ai/ai.go:42"; may be empty
	Message      string
	SuggestedFix string // optional one-line fix suggestion; may be empty
	// Patch is a unified diff attached after the one-line suggestion.
	// Empty means the finding is not auto-adoptable. omitempty keeps older
	// cache entries byte-compatible.
	Patch string `json:"patch,omitempty"`
}

// HasHigh reports whether any finding is high severity.
func HasHigh(findings []Finding) bool {
	for _, f := range findings {
		if f.Severity == "high" {
			return true
		}
	}
	return false
}

// ReviewParams carries everything GenerateReview needs.
type ReviewParams struct {
	Diff              []byte
	MaxChars          int                              // truncate each group beyond this, telling the model
	Retries           int                              // parse-retry count per group (0 = validate the first reply only)
	GroupMaxLines     int                              // diff is split into per-file groups whose combined changed lines stay under this; <= 0 = single group
	Concurrency       int                              // groups reviewed in parallel; <= 1 = serial
	Timeout           int                              // per-group timeout in seconds; <= 0 falls back to the http client timeout
	Rules             []string                         // project-specific rules appended to the review prompt
	RuleSets          []config.ReviewRule              // path-scoped rules; each group gets the union for its files
	Bundle            bool                             // bundle related files into the same review group before size-splitting
	SuggestFixes      bool                             // ask the model for a concrete fix suggestion per finding
	Strict            bool                             // whether the review runs in strict mode (affects cache key)
	Deterministic     bool                             // use a deterministic seed and cache results
	Seed              bool                             // send a seed to the model API
	Cache             bool                             // enable local result cache
	NoCache           bool                             // bypass the local cache for this run
	SessionPath       string                           // path to the repo-local session file ("" disables session recording)
	ResumeID          string                           // short/full session id to resume; "" starts fresh
	ValidateLocations bool                             // drop findings whose file/line is outside the diff
	CachePath         string                           // path to the repo-local cache file
	RepoRoot          string                           // repository root directory (for cache/session HMAC)
	Logf              func(format string, args ...any) // optional per-group progress log
	OnProgress        func(completed, total int)       // optional progress callback invoked as groups finish
	Agent             bool                             // multi-turn read-only tool loop; false keeps single-shot review
	MaxToolRounds     int                              // max tool rounds per group; <= 0 uses 16 when Agent is on
	SnapshotKind      string                           // index, head, or rev; required when Agent is true
	SnapshotRev       string                           // tree revision when SnapshotKind is rev
}

// GenerateReview asks the model to review the staged diff and returns the
// findings. The model must answer with one line per finding in the form
// "[high|medium|low] path:line - description", or "OK" when there is nothing
// to report. A reply that does not parse is retried in a fresh conversation
// that resends the diff with the unparsed lines fed back; lines that still do
// not parse are returned as advisory findings with an empty severity, so a
// broken reply is shown as advice instead of being dropped or blocking a
// commit.
//
// Large diffs are split into per-file groups (each group's combined changed
// lines stay under GroupMaxLines) that are reviewed one call at a time —
// small models miss issues in diffs that dilute their attention, but catch
// them when shown one file at a time. Findings from all groups are merged
// and sorted high → low.
func secretHitsToFindings(hits []redact.Hit, en bool) []Finding {
	if len(hits) == 0 {
		return nil
	}
	out := make([]Finding, 0, len(hits))
	for _, h := range hits {
		loc := h.File
		if h.Line > 0 {
			loc = fmt.Sprintf("%s:%d", h.File, h.Line)
		}
		msg := fmt.Sprintf("检测到疑似硬编码密钥 (%s)，请移除并改用环境变量或密钥管理（发往模型前已本地脱敏）", h.Rule)
		fix := "移除硬编码凭据，改为通过环境变量或安全密钥存储读取，并轮换已暴露的密钥"
		if en {
			msg = fmt.Sprintf("possible hardcoded secret detected (%s); remove it and load from environment or secret manager (redacted locally before LLM call)", h.Rule)
			fix = "Remove the hardcoded credential, read it from environment or secret storage, and rotate the exposed key"
		}
		out = append(out, Finding{
			Severity:     "high",
			Location:     loc,
			Message:      msg,
			SuggestedFix: fix,
		})
	}
	return out
}

func (c *Client) GenerateReview(ctx context.Context, p ReviewParams) ([]Finding, error) {
	var secretFindings []Finding
	if c.RedactSecrets {
		redactedDiff, hits := redact.RedactAndScanDiff(p.Diff, redact.Options{AllowPatterns: c.RedactAllowPatterns})
		p.Diff = redactedDiff
		secretFindings = secretHitsToFindings(hits, c.isEnglish())
		if len(secretFindings) > 0 && p.Logf != nil {
			p.Logf("review local secret scan flagged %d high-severity hit(s)", len(secretFindings))
		}
	}

	baseSeed := c.reviewBaseSeed(p)
	var ranges map[string][][2]int
	if p.ValidateLocations {
		ranges = parseDiffRanges(p.Diff)
	}
	var key string
	if (p.Cache && p.CachePath != "" && !p.NoCache) || p.SessionPath != "" {
		key = c.reviewCacheKey(p)
	}
	if p.Cache && p.CachePath != "" && !p.NoCache {
		if cached := c.loadCachedReview(p, key); cached != nil {
			if p.Logf != nil {
				p.Logf("review cache hit key=%s findings=%d", key, len(cached))
			}
			// A complete cached review makes any stale session for the same
			// diff/config unrecoverable; drop it so --resume does not offer a
			// session that would be skipped on the next run anyway.
			if p.SessionPath != "" {
				if err := DeleteReviewSession(p.SessionPath, key, p.RepoRoot); err != nil && p.Logf != nil {
					p.Logf("review cache hit: stale session cleanup failed: %v", err)
				}
			}
			filteredCached := c.filterValidLocations(p, cached, ranges)
			combined := make([]Finding, 0, len(secretFindings)+len(filteredCached))
			combined = append(combined, secretFindings...)
			combined = append(combined, filteredCached...)
			if len(combined) > 0 {
				sortFindings(combined)
				if p.ValidateLocations {
					combined = dedupFindingsByLocation(combined)
				}
			}
			return combined, nil
		}
	}

	// Session resume: --resume <short-id> picks up a previously interrupted
	// run. The session must match the current diff/config (same cache key),
	// otherwise the review would silently mix results from different diffs.
	var prev []Finding
	done := map[int]bool{}
	resumed := false
	if p.SessionPath != "" {
		if p.ResumeID != "" {
			s, serr := FindReviewSession(p.SessionPath, p.ResumeID, p.RepoRoot)
			if serr != nil {
				return nil, serr
			}
			if s.ID != key {
				return nil, fmt.Errorf("session %s does not match the current diff/config; re-run without --resume", p.ResumeID)
			}
			resumed = true
			prev = append(prev, s.Findings...)
			for _, n := range s.CompletedGroups {
				done[n] = true
			}
		}
	}

	runStarted := time.Now()
	groups := groupDiffWithLimit(reorderDiff(p.Diff, p.Bundle), p.GroupMaxLines, p.MaxChars)
	var allFiles []string
	if p.Bundle && len(groups) > 1 {
		allFiles = allDiffFilePaths(p.Diff)
	}
	if p.Logf != nil {
		p.Logf("review start groups=%d temperature=%v deterministic=%v seed=%v cache=%v base_seed=%d resumed=%v completed=%d",
			len(groups), c.Temperature, p.Deterministic, p.Seed, p.Cache, baseSeed, resumed, len(done))
	}
	if p.OnProgress != nil && len(groups) > 1 {
		p.OnProgress(len(done), len(groups))
	}

	var all []Finding
	all = append(all, prev...)
	var err error
	groupTimeout := time.Duration(p.Timeout) * time.Second

	// Session progress shared by both modes: done marks completed group
	// numbers (guarded by mu) and sessionFindings accumulates their
	// findings. sessionMu serializes disk persistence and progress callbacks
	// so concurrent workers always advance monotonically without lost updates.
	var mu sync.Mutex
	var sessionMu sync.Mutex
	sessionFindings := append([]Finding{}, prev...)
	record := func(groupNum int, groupFindings []Finding) {
		mu.Lock()
		done[groupNum] = true
		sessionFindings = append(sessionFindings, groupFindings...)
		mu.Unlock()

		sessionMu.Lock()
		defer sessionMu.Unlock()
		mu.Lock()
		completedSnap := sortedDoneKeys(done)
		findingsSnap := append([]Finding{}, sessionFindings...)
		mu.Unlock()
		if p.OnProgress != nil && len(groups) > 1 {
			p.OnProgress(len(completedSnap), len(groups))
		}
		c.saveSessionSnapshot(p, key, completedSnap, len(groups), findingsSnap, "")
	}

	if p.Concurrency > 1 && len(groups) > 1 {
		// Append, don't overwrite: all already carries the resumed session's
		// findings (prev); clobbering it would drop them from the output.
		var fresh []Finding
		fresh, err = c.reviewGroupsParallel(ctx, p, groups, allFiles, baseSeed, groupTimeout, done, &mu, record)
		all = append(all, fresh...)
	} else {
		for i, g := range groups {
			mu.Lock()
			skip := done[i+1]
			mu.Unlock()
			if skip {
				if p.Logf != nil {
					p.Logf("review group %d/%d skipped (completed in resumed session)", i+1, len(groups))
				}
				continue
			}
			groupCtx, cancel := c.groupContext(ctx, groupTimeout)
			var findings []Finding
			findings, err = c.reviewGroup(groupCtx, p, g, allFiles, i+1, len(groups), groupSeed(baseSeed, i))
			cancel()
			if err != nil {
				break
			}
			all = append(all, findings...)
			record(i+1, findings)
		}
	}
	modelFindings := c.filterValidLocations(p, all, ranges)
	if len(modelFindings) > 0 {
		sortFindings(modelFindings)
		if p.ValidateLocations {
			modelFindings = dedupFindingsByLocation(modelFindings)
		}
	}
	combined := make([]Finding, 0, len(secretFindings)+len(modelFindings))
	combined = append(combined, secretFindings...)
	combined = append(combined, modelFindings...)
	if len(combined) > 0 {
		sortFindings(combined)
		if p.ValidateLocations {
			combined = dedupFindingsByLocation(combined)
		}
	}
	if p.Logf != nil {
		u := c.Usage()
		p.Logf("review summary groups=%d findings=%d requests=%d tokens=%d (prompt=%d completion=%d) elapsed=%s err=%v",
			len(groups), len(combined), u.Requests, u.TotalTokens, u.PromptTokens, u.CompletionTokens, time.Since(runStarted).Round(time.Millisecond), err)
	}
	if err != nil {
		sessionMu.Lock()
		mu.Lock()
		completedSnap := sortedDoneKeys(done)
		findingsSnap := append([]Finding{}, sessionFindings...)
		nDone := len(done)
		mu.Unlock()
		serr := c.saveSessionSnapshot(p, key, completedSnap, len(groups), findingsSnap, err.Error())
		sessionMu.Unlock()
		if serr == nil && p.SessionPath != "" && key != "" && nDone > 0 {
			err = fmt.Errorf("%w\n%s", err, fmt.Sprintf(i18n.T("review_resume_hint"), ShortSessionID(key)))
		}
		return combined, err
	}

	// A successful run closes out any session left over from a failed run
	// with the same diff/config.
	if p.SessionPath != "" {
		if derr := DeleteReviewSession(p.SessionPath, key, p.RepoRoot); derr != nil && p.Logf != nil {
			p.Logf("review session delete failed: %v", derr)
		}
	}

	if p.Cache && p.CachePath != "" && !p.NoCache {
		if err := c.saveCachedReview(p, key, modelFindings); err != nil && p.Logf != nil {
			p.Logf("review cache save failed: %v", err)
		}
	}
	return combined, nil
}

// reviewBaseSeed returns a deterministic base seed for the whole review run.
// It is zero when deterministic mode is disabled; callers then pass nil seeds.
// The seed is constrained to a positive 32-bit range because several
// OpenAI-compatible providers (e.g. DashScope) reject larger integer values.
func (c *Client) reviewBaseSeed(p ReviewParams) int64 {
	if !p.Deterministic || !p.Seed {
		return 0
	}
	h := sha256.New()
	h.Write(p.Diff)
	fmt.Fprintf(h, "|%s|%s|%v|%v|%v|%s|%s|%v|%v|%s|%v|%v|%d|%s|%s|%d",
		c.model, c.baseURL, c.Temperature, p.SuggestFixes, p.Strict,
		strings.Join(p.Rules, "\x00"), c.effectiveLang(), p.Deterministic, p.Seed, ruleSetKey(p.RuleSets), p.Bundle,
		p.Agent, p.MaxToolRounds, p.SnapshotKind, p.SnapshotRev, reviewToolProtocol)
	var n uint32
	sum := h.Sum(nil)
	for i := 0; i < 4; i++ {
		n = (n << 8) | uint32(sum[i])
	}
	// Avoid 0 because we use it as the "no seed" sentinel.
	if n == 0 {
		n = 1
	}
	return int64(n)
}

func groupSeed(base int64, idx int) *int64 {
	if base == 0 {
		return nil
	}
	s := ((base + int64(idx) - 1) % 0x7fffffff) + 1
	if s == 0 {
		s = 1
	}
	return &s
}

// ruleSetKey renders rule sets in a stable form for seed/cache keys.
func ruleSetKey(sets []config.ReviewRule) string {
	if len(sets) == 0 {
		return ""
	}
	var b strings.Builder
	for _, rs := range sets {
		fmt.Fprintf(&b, "i:%s|x:%s|r:%s;",
			strings.Join(rs.Include, ","), strings.Join(rs.Exclude, ","), strings.Join(rs.Rules, "\x00"))
	}
	return b.String()
}

// groupRules returns the rules for one review group: the global rules plus
// the path-scoped rules of every file the group touches, deduplicated. An
// invalid glob in a rule set is logged (via Logf) and that set is skipped —
// config load already rejects malformed patterns, so this only guards
// against programmatically built params.
func groupRules(p ReviewParams, group []byte) []string {
	if len(p.RuleSets) == 0 {
		return p.Rules
	}
	seen := make(map[string]bool, len(p.Rules)+4)
	var out []string
	add := func(rules []string) {
		for _, r := range rules {
			if !seen[r] {
				seen[r] = true
				out = append(out, r)
			}
		}
	}
	add(p.Rules)
	for _, filePath := range diffFilePaths(group) {
		rules, err := config.MatchRules(nil, p.RuleSets, filePath)
		if err != nil {
			if p.Logf != nil {
				p.Logf("review rule matching skipped for %s: %v", filePath, err)
			}
			continue
		}
		add(rules)
	}
	return out
}

func (c *Client) reviewCacheKey(p ReviewParams) string {
	return MakeReviewCacheKeyAgent(p.Diff, c.model, c.baseURL, c.Temperature, p.Rules, p.SuggestFixes, p.Strict, c.effectiveLang(), p.Deterministic, p.Seed, p.GroupMaxLines, p.MaxChars, p.ValidateLocations, p.RuleSets, p.Bundle, p.Agent, p.MaxToolRounds, p.SnapshotKind, p.SnapshotRev)
}

func (c *Client) loadCachedReview(p ReviewParams, key string) []Finding {
	entries, err := LoadReviewCache(p.CachePath, p.RepoRoot)
	if err != nil {
		if p.Logf != nil {
			p.Logf("review cache load failed: %v", err)
		}
		return nil
	}
	return FindCachedReview(entries, key)
}

func (c *Client) saveCachedReview(p ReviewParams, key string, findings []Finding) error {
	entries, err := LoadReviewCache(p.CachePath, p.RepoRoot)
	if err != nil {
		return err
	}
	entries = append(entries, reviewCacheEntry{
		Key:       key,
		Findings:  findings,
		Timestamp: time.Now(),
	})
	entries = CompactReviewCache(entries)
	return SaveReviewCache(p.CachePath, entries, p.RepoRoot)
}

// groupContext returns a context for a single review group. If timeout is
// positive, the returned context has that deadline; otherwise the parent
// context is returned unchanged. The caller must call cancel.
func (c *Client) groupContext(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout > 0 {
		return context.WithTimeout(parent, timeout)
	}
	return context.WithCancel(parent)
}

// saveSessionSnapshot persists review progress so an interrupted run can be
// resumed. A run with no completed groups records nothing (nothing to
// resume from); a successful run deletes its session instead. Callers
// snapshot the done set and findings under their own lock before calling.
// It returns the save error, or nil when nothing needed saving.
func (c *Client) saveSessionSnapshot(p ReviewParams, key string, completed []int, total int, findings []Finding, runErr string) error {
	if p.SessionPath == "" || key == "" || len(completed) == 0 {
		return nil
	}
	entry := reviewSession{
		ID:              key,
		Timestamp:       time.Now(),
		CompletedGroups: completed,
		TotalGroups:     total,
		Findings:        findings,
		Error:           runErr,
	}
	if err := UpsertReviewSession(p.SessionPath, entry, p.RepoRoot); err != nil {
		if p.Logf != nil {
			p.Logf("review session save failed: %v", err)
		}
		return err
	}
	return nil
}

// sortedDoneKeys returns the completed group numbers in ascending order.
func sortedDoneKeys(done map[int]bool) []int {
	out := make([]int, 0, len(done))
	for n := range done {
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}

// reviewGroupsParallel reviews the groups through a worker pool. Local
// single-GPU models mostly queue concurrent requests (no speedup, no harm);
// remote providers run truly in parallel, cutting wall time by the worker
// count. Groups already in done (a resumed session) are skipped. The first
// error cancels everything still queued or in flight (fast-fail, matching
// the serial mode) and is returned; every group that completes calls record
// so session progress survives an interruption.
func (c *Client) reviewGroupsParallel(ctx context.Context, p ReviewParams, groups [][]byte, allFiles []string, baseSeed int64, groupTimeout time.Duration, done map[int]bool, mu *sync.Mutex, record func(groupNum int, findings []Finding)) ([]Finding, error) {
	workers := p.Concurrency
	if workers > len(groups) {
		workers = len(groups)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make([][]Finding, len(groups))
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	var firstErr atomic.Pointer[error]
	for i, g := range groups {
		wg.Add(1)
		go func(i int, g []byte) {
			defer wg.Done()
			mu.Lock()
			skip := done[i+1]
			mu.Unlock()
			if skip {
				if p.Logf != nil {
					p.Logf("review group %d/%d skipped (completed in resumed session)", i+1, len(groups))
				}
				return
			}
			select {
			case sem <- struct{}{}:
			case <-ctx.Done(): // a sibling failed before this group started
				return
			}
			defer func() { <-sem }()
			groupCtx, groupCancel := c.groupContext(ctx, groupTimeout)
			defer groupCancel()
			findings, err := c.reviewGroup(groupCtx, p, g, allFiles, i+1, len(groups), groupSeed(baseSeed, i))
			results[i] = findings
			if err != nil {
				e := err
				firstErr.CompareAndSwap(nil, &e)
				cancel()
				return
			}
			if record != nil {
				record(i+1, findings)
			}
		}(i, g)
	}
	wg.Wait()

	// Collect findings from groups that completed successfully, even if another
	// group failed. This lets callers show the user what was found before the
	// error occurred.
	var all []Finding
	for _, findings := range results {
		all = append(all, findings...)
	}
	var err error
	if e := firstErr.Load(); e != nil {
		err = *e
	}
	return all, err
}

// reviewGroup reviews one diff group (a single call, with parse retries).
func (c *Client) reviewGroup(ctx context.Context, p ReviewParams, group []byte, allFiles []string, num, total int, seed *int64) (findings []Finding, err error) {
	en := c.isEnglish()
	started := time.Now()
	if p.Logf != nil {
		p.Logf("review group %d/%d start chars=%d", num, total, len(group))
	}
	defer func() {
		if p.Logf != nil {
			status := "done"
			if err != nil {
				status = "failed"
			}
			p.Logf("review group %d/%d %s findings=%d elapsed=%s error=%v",
				num, total, status, len(findings), time.Since(started).Round(time.Millisecond), err)
		}
	}()
	diff := string(group)
	truncated := ""
	if p.MaxChars > 0 && len(diff) > p.MaxChars {
		diff = truncateUTF8(diff, p.MaxChars)
		truncated = "\n(Note: the diff was truncated for length.)"
	}

	prefix := ""
	if total > 1 {
		if en {
			prefix = fmt.Sprintf("(group %d/%d) ", num, total)
		} else {
			prefix = fmt.Sprintf("(第 %d/%d 组) ", num, total)
		}
	}
	manifest := reviewFileManifestLine(allFiles, en)
	sysPrompt := reviewPromptForLangs(groupRules(p, group), diffLanguages(group), p.SuggestFixes, en)
	wrappedDiff := wrapUntrustedData("diff", diff)
	messages := []chatMessage{
		{Role: "system", Content: sysPrompt},
		{Role: "user", Content: fmt.Sprintf("%s%s%s\n\n%s%s", manifest, prefix, reviewUserLead(en), wrappedDiff, truncated)},
	}

	if c.reviewAgentEnabled(p) {
		findings, err = c.reviewGroupAgent(ctx, p, group, allFiles, num, total, seed)
		if err == nil {
			return findings, nil
		}
		if err != errReviewToolsUnsupported {
			return nil, err
		}
		// Fall through to the single-shot path for this group and the rest
		// of the run (toolsUnsupported is already set).
	}

	raw, err := c.chat(ctx, messages, seed)
	if err != nil {
		return nil, fmt.Errorf("group %d/%d: %w", num, total, err)
	}
	findings, bad := parseReviewMode(raw, p.SuggestFixes)

	for attempt := 0; len(bad) > 0 && attempt < p.Retries; attempt++ {
		fixHint := reviewRetryFixHint(p.SuggestFixes, en)
		// Start a fresh conversation that resends the diff (the model needs it
		// to reproduce the findings) instead of replaying the previous raw
		// reply — that would grow the context on every failed attempt.
		messages = []chatMessage{
			{Role: "system", Content: sysPrompt},
			{Role: "user", Content: fmt.Sprintf(reviewRetryLead(en),
				strings.Join(bad, " / "), fixHint, prefix, wrappedDiff, truncated)},
		}
		raw, err = c.chat(ctx, messages, seed)
		if err != nil {
			return nil, fmt.Errorf("group %d/%d: %w", num, total, err)
		}
		// Accumulate instead of overwriting: a model may answer the feedback
		// with only the corrected lines, so round-1 findings must survive.
		newFindings, newBad := parseReviewMode(raw, p.SuggestFixes)
		findings = mergeFindings(findings, newFindings)
		bad = newBad
	}
	// Still-unparsed lines become advisory findings (empty severity) so the
	// user still sees them; they never count as high severity.
	for _, line := range bad {
		findings = append(findings, Finding{Message: line})
	}
	return findings, nil
}
