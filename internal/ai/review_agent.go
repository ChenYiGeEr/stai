package ai

import (
	"context"
	"fmt"
	"strings"

	"github.com/ChenYiGeEr/stai/internal/git"
)

var errReviewToolsUnsupported = fmt.Errorf("provider rejected review tools")

func (c *Client) reviewAgentEnabled(p ReviewParams) bool {
	if !p.Agent || c.toolsUnsupported.Load() {
		return false
	}
	if p.RepoRoot == "" || p.SnapshotKind == "" {
		return false
	}
	return true
}

func (p ReviewParams) reviewTree() git.ReviewTree {
	return git.ReviewTree{Dir: p.RepoRoot, Kind: p.SnapshotKind, Rev: p.SnapshotRev}
}

func (c *Client) reviewGroupAgent(ctx context.Context, p ReviewParams, group []byte, allFiles []string, num, total int, seed *int64) ([]Finding, error) {
	en := c.isEnglish()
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
	sysPrompt += reviewAgentInstruction(en)
	wrappedDiff := wrapUntrustedData("diff", diff)
	messages := []chatMessage{
		{Role: "system", Content: sysPrompt},
		{Role: "user", Content: fmt.Sprintf("%s%s%s\n\n%s%s", manifest, prefix, reviewUserLead(en), wrappedDiff, truncated)},
	}

	rt := reviewToolRuntime{
		tree:   p.reviewTree(),
		diff:   p.Diff,
		redact: c.RedactSecrets,
		allow:  c.RedactAllowPatterns,
	}
	tools := reviewToolDefs()
	maxRounds := p.MaxToolRounds
	if maxRounds < 1 {
		maxRounds = 16
	}

	var raw string
	for round := 0; ; round++ {
		msg, err := c.chatTurn(ctx, messages, seed, tools)
		if err != nil {
			if isToolsUnsupported(err) {
				c.toolsUnsupported.Store(true)
				if p.Logf != nil {
					p.Logf("review agent: provider rejected tools; falling back to single-shot review: %v", err)
				} else if c.Logf != nil {
					c.Logf("review agent: provider rejected tools; falling back to single-shot review: %v", err)
				}
				return nil, errReviewToolsUnsupported
			}
			return nil, fmt.Errorf("group %d/%d: %w", num, total, err)
		}
		if len(msg.ToolCalls) == 0 {
			raw = msg.Content
			break
		}
		if round >= maxRounds {
			if p.Logf != nil {
				p.Logf("review group %d/%d tool rounds reached %d; requesting final findings", num, total, maxRounds)
			}
			messages = append(messages, msg)
			for i, tc := range msg.ToolCalls {
				messages = append(messages, chatMessage{
					Role:       "tool",
					ToolCallID: toolCallID(tc, i),
					Content:    prepareToolResult("error: tool round budget exhausted; do not call more tools", c.RedactSecrets, c.RedactAllowPatterns),
				})
			}
			messages = append(messages, chatMessage{Role: "user", Content: reviewAgentFinalLead(en)})
			final, ferr := c.chatTurn(ctx, messages, seed, nil)
			if ferr != nil {
				return nil, fmt.Errorf("group %d/%d: %w", num, total, ferr)
			}
			raw = final.Content
			break
		}
		messages = append(messages, chatMessage{
			Role:      "assistant",
			Content:   msg.Content,
			ToolCalls: msg.ToolCalls,
		})
		for i, tc := range msg.ToolCalls {
			result := rt.execute(tc.Function.Name, toolCallArgs(tc))
			messages = append(messages, chatMessage{
				Role:       "tool",
				ToolCallID: toolCallID(tc, i),
				Content:    prepareToolResult(result, c.RedactSecrets, c.RedactAllowPatterns),
			})
		}
	}

	findings, bad := parseReviewMode(raw, p.SuggestFixes)
	for attempt := 0; len(bad) > 0 && attempt < p.Retries; attempt++ {
		fixHint := reviewRetryFixHint(p.SuggestFixes, en)
		retry := []chatMessage{
			{Role: "system", Content: sysPrompt},
			{Role: "user", Content: fmt.Sprintf(reviewRetryLead(en),
				strings.Join(bad, " / "), fixHint, prefix, wrappedDiff, truncated)},
		}
		retryRaw, err := c.chat(ctx, retry, seed)
		if err != nil {
			return nil, fmt.Errorf("group %d/%d: %w", num, total, err)
		}
		newFindings, newBad := parseReviewMode(retryRaw, p.SuggestFixes)
		findings = mergeFindings(findings, newFindings)
		bad = newBad
	}
	for _, line := range bad {
		findings = append(findings, Finding{Message: line})
	}
	return findings, nil
}

func reviewAgentInstruction(en bool) string {
	if en {
		return "\n\nYou have read-only tools: file_read, file_read_diff, file_find, code_search. Before any non-local conclusion, use them to inspect the selected snapshot and this diff. Tools cannot write files or run arbitrary commands. After gathering context, output findings in the required format only."
	}
	return "\n\n你可以使用只读工具:file_read、file_read_diff、file_find、code_search。在给出非局部结论前,先用这些工具查看选定快照与本次 diff。工具不能写文件,也不能执行任意命令。收集足够上下文后,只按约定格式输出 findings。"
}

func reviewAgentFinalLead(en bool) string {
	if en {
		return "Tool round limit reached. Using the context already collected, output ALL findings now in the required format, or OK if there are none. Do not call tools."
	}
	return "工具轮数已达上限。请根据已收集的上下文立即按约定格式输出全部 findings,没有问题则只输出 OK。不要再调用工具。"
}
