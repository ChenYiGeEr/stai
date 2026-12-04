package ai

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/i18n"
)

// GenerateCommit asks the model for a commit message for the given diff and
// normalizes the reply (models love wrapping output in code fences). A reply
// that violates the rules is sent back in the same conversation with the
// failure reason, up to cfg.Retries times. If it is still invalid, an error
// is returned so the caller can tell the user instead of using a bad message.
func (c *Client) GenerateCommit(ctx context.Context, cfg config.Commit, diff []byte) (string, error) {
	en := c.isEnglish()
	body := string(diff)
	truncated := ""
	if cfg.MaxDiffChars > 0 && len(body) > cfg.MaxDiffChars {
		body = truncateUTF8(body, cfg.MaxDiffChars)
		truncated = "\n(Note: the diff was truncated for length.)"
	}

	files, changedLines := diffStats(diff)
	messages := []chatMessage{
		{Role: "system", Content: buildCommitSystemPromptLang(cfg, en)},
		{Role: "user", Content: fmt.Sprintf("%s\n\n%s\n\n%s%s",
			diffStatsLine(files, changedLines, en), commitUserLead(en), wrapUntrustedData("diff", body), truncated)},
	}

	raw, err := c.chat(ctx, messages, nil)
	if err != nil {
		return "", err
	}
	msg := cleanMessage(raw)
	reason := validateCommitLang(msg, cfg, en)

	for attempt := 0; reason != "" && attempt < cfg.Retries; attempt++ {
		messages = append(messages,
			chatMessage{Role: "assistant", Content: raw},
			chatMessage{Role: "user", Content: fmt.Sprintf(commitRetryLead(en), reason)},
		)
		raw, err = c.chat(ctx, messages, nil)
		if err != nil {
			return "", err
		}
		msg = cleanMessage(raw)
		reason = validateCommitLang(msg, cfg, en)
	}
	if reason != "" {
		return "", fmt.Errorf("%s: %s", i18n.T("err_commit_invalid"), reason)
	}
	return msg, nil
}

// GeneratePR generates a one-line Conventional Commits title and the markdown
// PR description body in a SINGLE model call (F1 contract): the reply's
// first line is the title, a blank line follows, then the body with the
// ## Summary / ## Main changes sections. The title is validated like a
// commit subject and the body must contain "## " sections; non-conforming
// replies are retried per cfg.Retries.
func (c *Client) GeneratePR(ctx context.Context, cfg config.Commit, diff []byte) (title, body string, err error) {
	return c.GeneratePRWithTemplate(ctx, cfg, diff, "")
}

// GeneratePRWithTemplate is GeneratePR that, when template is non-empty,
// fills out the repository's PR template sections instead of the default
// ## Summary / ## Main changes format.
func (c *Client) GeneratePRWithTemplate(ctx context.Context, cfg config.Commit, diff []byte, template string) (title, body string, err error) {
	en := c.isEnglish()
	template = strings.TrimSpace(template)
	diffBody := string(diff)
	truncated := ""
	if cfg.MaxDiffChars > 0 && len(diffBody) > cfg.MaxDiffChars {
		if c.Logf != nil {
			c.Logf("pr diff truncated: %d -> %d chars", len(diffBody), cfg.MaxDiffChars)
		}
		diffBody = truncateUTF8(diffBody, cfg.MaxDiffChars)
		truncated = "\n(Note: the diff was truncated for length.)"
	}
	files, changedLines := diffStats(diff)
	var userContent string
	if template != "" {
		userContent = fmt.Sprintf("%s\n\n%s\n%s\n\n%s\n\n%s%s",
			diffStatsLine(files, changedLines, en),
			prTemplateHeader(en), wrapUntrustedData("template", template),
			prUserLead(en), wrapUntrustedData("diff", diffBody), truncated)
	} else {
		userContent = fmt.Sprintf("%s\n\n%s\n\n%s%s",
			diffStatsLine(files, changedLines, en), prUserLead(en), wrapUntrustedData("diff", diffBody), truncated)
	}
	messages := []chatMessage{
		{Role: "system", Content: prSystemPromptWithTemplate(cfg, template, en)},
		{Role: "user", Content: userContent},
	}

	requireH2 := template == "" || strings.Contains(template, "## ")
	raw, err := c.chat(ctx, messages, nil)
	if err != nil {
		return "", "", err
	}
	title, body, reason := splitPRReplyLang(cleanMessage(raw), cfg, en, requireH2)

	for attempt := 0; reason != "" && attempt < cfg.Retries; attempt++ {
		messages = append(messages,
			chatMessage{Role: "assistant", Content: raw},
			chatMessage{Role: "user", Content: fmt.Sprintf(prRetryLead(en), reason)},
		)
		raw, err = c.chat(ctx, messages, nil)
		if err != nil {
			return "", "", err
		}
		title, body, reason = splitPRReplyLang(cleanMessage(raw), cfg, en, requireH2)
	}
	if reason != "" {
		return "", "", fmt.Errorf("%s: %s", i18n.T("err_pr_invalid"), reason)
	}
	return title, body, nil
}

// splitPRReply cuts a model reply into its title line and description body
// using the package-level language.
func splitPRReply(msg string, cfg config.Commit) (title, body, reason string) {
	return splitPRReplyLang(msg, cfg, langIsEnglish(), true)
}

// splitPRReplyLang cuts a model reply into its title line and description body
// per the F1 contract. It returns a short reason suitable for feeding back to
// the model when the reply does not conform.
func splitPRReplyLang(msg string, cfg config.Commit, en, requireH2 bool) (title, body, reason string) {
	msg = strings.TrimSpace(msg)
	nl := strings.Index(msg, "\n")
	if nl < 0 {
		return "", "", prPartReason("structure", en)
	}
	title = strings.TrimSpace(msg[:nl])
	body = strings.TrimSpace(msg[nl+1:])
	if title == "" || body == "" {
		return "", "", prPartReason("structure", en)
	}
	if m := conventionalSubject.FindStringSubmatch(title); m == nil {
		if en {
			return "", "", fmt.Sprintf("title line %q does not match the required type(scope): summary format", title)
		}
		return "", "", fmt.Sprintf("标题行 %q 不符合 type(scope): 概要 的格式", title)
	} else if !contains(cfg.Types, m[1]) {
		if en {
			return "", "", fmt.Sprintf("type %q is not in the allowed list (allowed: %s)", m[1], strings.Join(cfg.Types, ", "))
		}
		return "", "", fmt.Sprintf("type %q 不在允许列表中（允许：%s）", m[1], strings.Join(cfg.Types, ", "))
	}
	if !en && !containsCJK(title) {
		return "", "", "标题不是中文"
	}
	if requireH2 && !strings.Contains(body, "## ") {
		return "", "", prPartReason("sections", en)
	}
	return title, body, ""
}

// prPartReason returns the bilingual reason for the two structural checks in
// splitPRReplyLang.
func prPartReason(kind string, en bool) string {
	if kind == "sections" {
		if en {
			return "the description body must contain '## ' section headings"
		}
		return "描述正文必须包含 '## ' 小节标题"
	}
	if en {
		return "the reply must be a title line, a blank line, then the description body"
	}
	return "回复必须是第一行标题、空一行、然后是描述正文"
}

// GenerateStashMsg asks the model for a concise one-line stash message
// describing the working tree diff.
func (c *Client) GenerateStashMsg(ctx context.Context, cfg config.Commit, diff []byte) (string, error) {
	en := c.isEnglish()
	body := string(diff)
	truncated := ""
	if cfg.MaxDiffChars > 0 && len(body) > cfg.MaxDiffChars {
		body = truncateUTF8(body, cfg.MaxDiffChars)
		truncated = "\n(Note: the diff was truncated for length.)"
	}
	files, changedLines := diffStats(diff)
	messages := []chatMessage{
		{Role: "system", Content: stashMsgSystemPrompt(cfg, en)},
		{Role: "user", Content: fmt.Sprintf("%s\n\n%s\n\n%s%s",
			diffStatsLine(files, changedLines, en), stashUserLead(en), body, truncated)},
	}
	raw, err := c.chat(ctx, messages, nil)
	if err != nil {
		return "", err
	}
	msg := strings.SplitN(cleanMessage(raw), "\n", 2)[0]
	if msg == "" {
		return "", fmt.Errorf("%s", i18n.T("err_empty_stash"))
	}
	return msg, nil
}

// GeneratePRTitle asks the model for a one-line PR title for the given
// branch diff. It follows the same Conventional Commits style as commit
// messages but is allowed to be slightly broader (it describes the whole
// branch, not just the next commit).
func (c *Client) GeneratePRTitle(ctx context.Context, cfg config.Commit, diff []byte) (string, error) {
	en := c.isEnglish()
	body := string(diff)
	truncated := ""
	if cfg.MaxDiffChars > 0 && len(body) > cfg.MaxDiffChars {
		if c.Logf != nil {
			c.Logf("pr-title diff truncated: %d -> %d chars", len(body), cfg.MaxDiffChars)
		}
		body = truncateUTF8(body, cfg.MaxDiffChars)
		truncated = "\n(Note: the diff was truncated for length.)"
	}
	files, changedLines := diffStats(diff)
	messages := []chatMessage{
		{Role: "system", Content: prTitleSystemPrompt(cfg, en)},
		{Role: "user", Content: fmt.Sprintf("%s\n\n%s\n\n%s%s",
			diffStatsLine(files, changedLines, en), prTitleUserLead(en), body, truncated)},
	}
	raw, err := c.chat(ctx, messages, nil)
	if err != nil {
		return "", err
	}
	msg := strings.SplitN(cleanMessage(raw), "\n", 2)[0]
	if msg == "" {
		return "", fmt.Errorf("%s", i18n.T("err_empty_pr_title"))
	}
	return msg, nil
}

// GenerateExplanation asks the model to explain the content of a single file
// (or selected snippet) in plain language. The reply is cleaned but not
// rigidly validated.
func (c *Client) GenerateExplanation(ctx context.Context, cfg config.Commit, path string, content []byte) (string, error) {
	en := c.isEnglish()
	body := string(content)
	truncated := ""
	if cfg.MaxDiffChars > 0 && len(body) > cfg.MaxDiffChars {
		body = truncateUTF8(body, cfg.MaxDiffChars)
		truncated = "\n(Note: the content was truncated for length.)"
	}
	messages := []chatMessage{
		{Role: "system", Content: explainSystemPrompt(cfg, en)},
		{Role: "user", Content: fmt.Sprintf("%s\n\n%s%s", explainUserLead(path, en), wrapUntrustedData("file", body), truncated)},
	}
	raw, err := c.chatText(ctx, messages)
	if err != nil {
		return "", err
	}
	return cleanMessage(raw), nil
}

// GenerateSplitSuggestion asks the model to group a diff into logical commits.
// It returns a markdown description of the proposed groups.
func (c *Client) GenerateSplitSuggestion(ctx context.Context, cfg config.Commit, diff []byte) (string, error) {
	en := c.isEnglish()
	body := string(diff)
	truncated := ""
	if cfg.MaxDiffChars > 0 && len(body) > cfg.MaxDiffChars {
		body = truncateUTF8(body, cfg.MaxDiffChars)
		truncated = "\n(Note: the diff was truncated for length.)"
	}
	files, changedLines := diffStats(diff)
	messages := []chatMessage{
		{Role: "system", Content: splitSystemPrompt(cfg, en)},
		{Role: "user", Content: fmt.Sprintf("%s\n\n%s\n\n%s%s",
			diffStatsLine(files, changedLines, en), splitUserLead(en), body, truncated)},
	}
	raw, err := c.chatText(ctx, messages)
	if err != nil {
		return "", err
	}
	return cleanMessage(raw), nil
}

// GenerateChangelog asks the model for a markdown changelog from the provided
// git log/diff summary. The caller builds the input from git log and tags.
func (c *Client) GenerateChangelog(ctx context.Context, cfg config.Commit, input string) (string, error) {
	en := c.isEnglish()
	truncated := ""
	if cfg.MaxDiffChars > 0 && len(input) > cfg.MaxDiffChars {
		input = truncateUTF8(input, cfg.MaxDiffChars)
		truncated = "\n(Note: the input was truncated for length.)"
	}
	messages := []chatMessage{
		{Role: "system", Content: changelogSystemPrompt(cfg, en)},
		{Role: "user", Content: fmt.Sprintf("%s\n\n%s%s", changelogUserLead(en), input, truncated)},
	}
	raw, err := c.chatText(ctx, messages)
	if err != nil {
		return "", err
	}
	return cleanMessage(raw), nil
}

// GenerateCommitExplanation explains a single historical commit (metadata + diff).
func (c *Client) GenerateCommitExplanation(ctx context.Context, cfg config.Commit, rev string, commitShow []byte) (string, error) {
	en := c.isEnglish()
	body := string(commitShow)
	truncated := ""
	if cfg.MaxDiffChars > 0 && len(body) > cfg.MaxDiffChars {
		body = truncateUTF8(body, cfg.MaxDiffChars)
		truncated = "\n(Note: the commit diff was truncated for length.)"
	}
	messages := []chatMessage{
		{Role: "system", Content: explainCommitSystemPrompt(en)},
		{Role: "user", Content: fmt.Sprintf("%s\n\n%s%s", explainCommitUserLead(rev, en), wrapUntrustedData("commit", body), truncated)},
	}
	raw, err := c.chatText(ctx, messages)
	if err != nil {
		return "", err
	}
	return cleanMessage(raw), nil
}

// GenerateWhyExplanation summarizes `git log -L` history for a file line range.
func (c *Client) GenerateWhyExplanation(ctx context.Context, cfg config.Commit, target string, history []byte) (string, error) {
	en := c.isEnglish()
	body := string(history)
	truncated := ""
	if cfg.MaxDiffChars > 0 && len(body) > cfg.MaxDiffChars {
		body = truncateUTF8(body, cfg.MaxDiffChars)
		truncated = "\n(Note: the git history was truncated for length.)"
	}
	messages := []chatMessage{
		{Role: "system", Content: whySystemPrompt(en)},
		{Role: "user", Content: fmt.Sprintf("%s\n\n%s%s", whyUserLead(target, en), wrapUntrustedData("history", body), truncated)},
	}
	raw, err := c.chatText(ctx, messages)
	if err != nil {
		return "", err
	}
	return cleanMessage(raw), nil
}

// GenerateSquashMsg produces a single Conventional Commits message summarizing
// a branch's commit log and combined diff (e.g. for rebase squash or PR squash merge).
func (c *Client) GenerateSquashMsg(ctx context.Context, cfg config.Commit, baseRef string, commitLog, diff []byte) (string, error) {
	en := c.isEnglish()
	logStr := strings.TrimSpace(string(commitLog))
	diffBody := string(diff)
	truncated := ""
	maxDiff := cfg.MaxDiffChars
	if maxDiff > 0 {
		// Reserve up to 20% of budget for the branch commit log.
		logBudget := maxDiff / 5
		if logBudget > 0 && len(logStr) > logBudget {
			logStr = truncateUTF8(logStr, logBudget) + "\n(Note: commit log truncated.)"
		}
		diffBudget := maxDiff - len(logStr)
		if diffBudget < 1000 {
			diffBudget = 1000
		}
		if len(diffBody) > diffBudget {
			diffBody = truncateUTF8(diffBody, diffBudget)
			truncated = "\n(Note: the diff was truncated for length.)"
		}
	}
	files, changedLines := diffStats(diff)
	var userBuf strings.Builder
	userBuf.WriteString(diffStatsLine(files, changedLines, en))
	userBuf.WriteString("\n\n")
	userBuf.WriteString(squashUserLead(baseRef, en))
	if logStr != "" {
		if en {
			userBuf.WriteString("\n\nCommits in branch:\n")
		} else {
			userBuf.WriteString("\n\n分支提交记录:\n")
		}
		userBuf.WriteString(wrapUntrustedData("log", logStr))
	}
	if en {
		userBuf.WriteString("\n\nCombined diff:\n")
	} else {
		userBuf.WriteString("\n\n合并总 diff:\n")
	}
	userBuf.WriteString(wrapUntrustedData("diff", diffBody))
	userBuf.WriteString(truncated)

	messages := []chatMessage{
		{Role: "system", Content: buildCommitSystemPromptLang(cfg, en)},
		{Role: "user", Content: userBuf.String()},
	}
	raw, err := c.chat(ctx, messages, nil)
	if err != nil {
		return "", err
	}
	msg := cleanMessage(raw)
	reason := validateCommitLang(msg, cfg, en)
	for attempt := 0; reason != "" && attempt < cfg.Retries; attempt++ {
		messages = append(messages,
			chatMessage{Role: "assistant", Content: raw},
			chatMessage{Role: "user", Content: fmt.Sprintf(commitRetryLead(en), reason)},
		)
		raw, err = c.chat(ctx, messages, nil)
		if err != nil {
			return "", err
		}
		msg = cleanMessage(raw)
		reason = validateCommitLang(msg, cfg, en)
	}
	if reason != "" {
		return "", fmt.Errorf("%s: %s", i18n.T("err_commit_invalid"), reason)
	}
	return msg, nil
}

var conventionalSubject = regexp.MustCompile(`^([a-z]+)(\([^)]*\))?: .+`)

// validateCommit validates msg using the package-level language.
func validateCommit(msg string, cfg config.Commit) string {
	return validateCommitLang(msg, cfg, langIsEnglish())
}

// validateCommitLang returns "" when the message obeys the rules, otherwise a
// short reason suitable for feeding back to the model.
func validateCommitLang(msg string, cfg config.Commit, en bool) string {
	subject := strings.SplitN(msg, "\n", 2)[0]
	m := conventionalSubject.FindStringSubmatch(subject)
	if m == nil {
		if en {
			return fmt.Sprintf("subject %q does not match the required type(scope): summary format", subject)
		}
		return fmt.Sprintf("subject %q 不符合 type(scope): 概要 的格式", subject)
	}
	if !contains(cfg.Types, m[1]) {
		if en {
			return fmt.Sprintf("type %q is not in the allowed list (allowed: %s)", m[1], strings.Join(cfg.Types, ", "))
		}
		return fmt.Sprintf("type %q 不在允许列表中（允许：%s）", m[1], strings.Join(cfg.Types, ", "))
	}
	// The CJK check only guards Chinese output; English output is trusted.
	if !en && !containsCJK(msg) {
		return "输出不是中文"
	}
	return ""
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func containsCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
