package ai

import (
	"context"
	"fmt"
	"strings"
)

// ChatTurn is one message in a multi-turn `stai chat` conversation.
type ChatTurn struct {
	Role    string // "user" or "assistant"
	Content string
}

// Model returns the currently configured model name on the client.
func (c *Client) Model() string {
	if c == nil {
		return ""
	}
	return c.model
}

// SetModel updates the model used for subsequent requests on this client.
func (c *Client) SetModel(model string) {
	if c != nil && strings.TrimSpace(model) != "" {
		c.model = strings.TrimSpace(model)
	}
}

// SetReasoningEffort sets the OpenAI reasoning_effort level on this client.
func (c *Client) SetReasoningEffort(effort string) {
	if c != nil {
		c.ReasoningEffort = strings.TrimSpace(effort)
	}
}

// ChatSystemPrompt builds the bilingual system prompt for `stai chat`,
// grounding the assistant in the repository's live git snapshot while
// enforcing prompt-injection boundaries and safe-git command guidance.
func ChatSystemPrompt(snapshot string, en bool) string {
	wrapped := wrapUntrustedData("repo_state", snapshot)
	if en {
		return `You are stai, an expert Git workflow assistant chatting with a developer about their local Git repository.
Obey these rules strictly:
1. Reply in English concisely and practically.
2. Base your advice strictly on the live repository state provided below and any command outputs shared in the conversation. Never fabricate commit hashes, branches, or files that are not shown.
3. Whenever you recommend executing a Git command, put each concrete command inside a fenced code block (e.g. ` + "```bash\ngit ...\n```" + `) starting with "git ". Tell the user they can run it directly with "!git ..." or "/run".
4. Prefer safe, reversible Git operations by default: e.g. recommend "git revert" over "git reset --hard" for already-pushed commits; warn clearly before any destructive command (reset --hard, push --force, clean -fd, branch -D, rebase).
5. When the user asks to recover from a mistake (lost commits, bad reset/rebase, detached HEAD), inspect the reflog entries in the snapshot and give exact recovery steps.` + untrustedDataRule(true) + "\n\nCurrent repository snapshot:\n" + wrapped
	}
	return `你是 stai,一位精通 Git 工作流的资深助手,正在就用户本机的 Git 仓库进行对话。
严格遵守以下规则:
1. 使用中文简洁、务实地回答。
2. 严格依据下方提供的实时仓库状态与对话中已执行的命令输出作答,绝不编造不存在的 commit hash、分支名或文件。
3. 每当建议用户执行 Git 命令时,请把具体可执行的命令放在代码块中(例如 ` + "```bash\ngit ...\n```" + `),每条命令以 "git " 开头;提醒用户可直接输入 "!git ..." 或 "/run" 执行。
4. 优先推荐安全、可逆的 Git 操作:例如对已推送的提交优先建议 "git revert" 而非 "git reset --hard";涉及破坏性操作(reset --hard、push --force、clean -fd、branch -D、rebase)时务必明确提示风险。
5. 当用户需要救火/恢复误操作(reset 丢改动、rebase 错乱、游离 HEAD 等)时,优先结合快照中的 reflog 给出精确的恢复命令与 commit hash。` + untrustedDataRule(false) + "\n\n当前仓库实时快照:\n" + wrapped
}

// ChatConversation sends a multi-turn conversation (system + history) to the
// model. When onDelta is non-nil, streams deltas via SSE; otherwise runs a
// standard chat completion. All user messages are automatically redacted by
// the underlying client when RedactSecrets is enabled.
func (c *Client) ChatConversation(ctx context.Context, system string, history []ChatTurn, onDelta func(string)) (string, error) {
	messages := make([]chatMessage, 0, len(history)+1)
	if system != "" {
		messages = append(messages, chatMessage{Role: "system", Content: system})
	}
	for _, t := range history {
		role := t.Role
		if role != "user" && role != "assistant" {
			role = "user"
		}
		messages = append(messages, chatMessage{Role: role, Content: t.Content})
	}
	if onDelta != nil {
		text, _, err := c.chatStream(ctx, messages, nil, onDelta)
		return strings.TrimSpace(text), err
	}
	text, err := c.chat(ctx, messages, nil)
	return strings.TrimSpace(text), err
}

// ExtractGitCommands scans an assistant markdown reply and returns ordered,
// deduplicated single-line `git ...` commands suggested in fenced code blocks
// (falling back to inline backticked `git ...` commands when no code block
// contains one). Multi-command shell pipelines or placeholders like `<sha>`
// are kept visible to the user on `/run` pre-fill so the user can edit before
// pressing Enter.
func ExtractGitCommands(reply string) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(cmd string) {
		cmd = strings.TrimSpace(cmd)
		cmd = strings.TrimPrefix(cmd, "$ ")
		cmd = strings.TrimPrefix(cmd, "!")
		if strings.HasPrefix(cmd, "git ") && !seen[cmd] {
			seen[cmd] = true
			out = append(out, cmd)
		}
	}

	// Pass 1: fenced code blocks.
	lines := strings.Split(reply, "\n")
	inFence := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inFence = !inFence
			continue
		}
		if !inFence {
			continue
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "$ git ") {
			add(strings.TrimPrefix(trimmed, "$ "))
		} else if strings.HasPrefix(trimmed, "git ") {
			add(trimmed)
		} else if strings.HasPrefix(trimmed, "!git ") {
			add(strings.TrimPrefix(trimmed, "!"))
		}
	}
	if len(out) > 0 {
		return out
	}

	// Pass 2: inline backticks `git ...` as fallback.
	rest := reply
	for {
		start := strings.IndexByte(rest, '`')
		if start < 0 {
			break
		}
		rest = rest[start+1:]
		end := strings.IndexByte(rest, '`')
		if end < 0 {
			break
		}
		seg := strings.TrimSpace(rest[:end])
		rest = rest[end+1:]
		if !strings.Contains(seg, "\n") {
			if strings.HasPrefix(seg, "!git ") {
				seg = strings.TrimPrefix(seg, "!")
			}
			if strings.HasPrefix(seg, "git ") {
				add(seg)
			}
		}
	}
	return out
}

// WrapChatUserContext formats auxiliary context injected by slash commands
// (e.g. /diff, /show, or !git output) inside an untrusted data tag so the
// model treats it strictly as data.
func WrapChatUserContext(tag, header, body string) string {
	return fmt.Sprintf("%s\n%s", header, wrapUntrustedData(tag, body))
}
