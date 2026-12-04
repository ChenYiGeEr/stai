package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/git"
)

const maxMCPExplainBytes = 2 << 20 // 2 MiB safety cap for explain_file reads

// cmdMCP implements "stai mcp": a Model Context Protocol server over stdio
// (newline-delimited JSON-RPC 2.0). It exposes stai's review capability to
// MCP clients such as Claude Code or Cursor. Everything the protocol does
// not own (progress, diagnostics) goes to the log file or stderr — never to
// stdout, which is reserved for protocol messages.
func cmdMCP(args []string) {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	fs.Parse(args)
	cfg := loadConfig()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Cancel in-flight reviews when the client disconnects (stdin EOF
	// handled by serveMCP) or the process is asked to terminate.
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sig
		cancel()
	}()

	if err := serveMCP(cfg, ctx); err != nil {
		fatal(err)
	}
}

// mcpRequest is one JSON-RPC request or notification from the client.
type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// mcpResponse is one JSON-RPC response to the client.
type mcpResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// serveMCP reads requests from stdin and writes responses to stdout until
// stdin closes. A failed stdout write (client gone, pipe closed) aborts the
// loop — there is no one left to answer. ctx is cancelled on stdin close or
// termination signal, unblocking any review in flight.
func serveMCP(cfg config.Config, ctx context.Context) error {
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64*1024), 16*1024*1024) // diffs can be large
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()

	lines := make(chan string)
	scanErr := make(chan error, 1)
	go func() {
		defer close(lines)
		for in.Scan() {
			select {
			case lines <- in.Text():
			case <-ctx.Done():
				return
			}
		}
		scanErr <- in.Err()
	}()

	for {
		select {
		case <-ctx.Done():
			// Graceful shutdown on signal; cancel in-flight work.
			return nil
		case line, ok := <-lines:
			if !ok {
				return <-scanErr
			}
			if err := handleMCPLine(cfg, ctx, out, line); err != nil {
				return err
			}
		}
	}
}

func handleMCPLine(cfg config.Config, ctx context.Context, out *bufio.Writer, line string) error {
	line = strings.TrimSpace(line)
	if line == "" {
		return nil
	}
	var req mcpRequest
	if err := json.Unmarshal([]byte(line), &req); err != nil {
		logf("mcp: malformed line: %v", err)
		resp := mcpResponse{JSONRPC: "2.0", ID: nil, Error: &mcpError{Code: -32700, Message: "Parse error"}}
		return writeMCPResponse(out, resp)
	}
	if strings.HasPrefix(req.Method, "notifications/") {
		return nil // notifications expect no response
	}
	resp := handleMCP(cfg, ctx, req)
	return writeMCPResponse(out, resp)
}

func writeMCPResponse(out *bufio.Writer, resp mcpResponse) error {
	b, err := json.Marshal(resp)
	if err != nil {
		b, _ = json.Marshal(mcpResponse{JSONRPC: "2.0", ID: resp.ID,
			Error: &mcpError{Code: -32603, Message: err.Error()}})
	}
	if _, err := out.Write(b); err != nil {
		return err
	}
	if err := out.WriteByte('\n'); err != nil {
		return err
	}
	return out.Flush()
}

// handleMCP dispatches one request to its handler.
func handleMCP(cfg config.Config, ctx context.Context, req mcpRequest) mcpResponse {
	switch req.Method {
	case "initialize":
		return okResp(req, map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "stai", "version": version},
		})
	case "ping":
		return okResp(req, map[string]any{})
	case "tools/list":
		return okResp(req, map[string]any{"tools": []any{
			reviewDiffTool(),
			generateCommitMessageTool(),
			generatePRDescriptionTool(),
			explainFileTool(),
		}})
	case "tools/call":
		return callTool(cfg, ctx, req)
	default:
		return mcpResponse{JSONRPC: "2.0", ID: req.ID,
			Error: &mcpError{Code: -32601, Message: "method not found: " + req.Method}}
	}
}

func okResp(req mcpRequest, result any) mcpResponse {
	return mcpResponse{JSONRPC: "2.0", ID: req.ID, Result: result}
}

// reviewDiffTool describes the read-only diff review tool.
func reviewDiffTool() map[string]any {
	return map[string]any{
		"name": "review_diff",
		"description": "Review a git diff with stai's AI review. " +
			"Pass diff text directly, or a repo_dir to review its staged changes (or branch changes when base_ref is set). " +
			"Read-only: never modifies the worktree, index, or review manifest. Returns {complete, error, findings[]}.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"diff": map[string]any{
					"type":        "string",
					"description": "Unified diff text to review. Optional when repo_dir is given.",
				},
				"repo_dir": map[string]any{
					"type":        "string",
					"description": "Repository path whose staged (or branch) changes should be reviewed. Optional when diff is given.",
				},
				"base_ref": map[string]any{
					"type":        "string",
					"description": "Optional git base ref (e.g. origin/main) to review the branch diff instead of staged changes.",
				},
				"no_cache": map[string]any{
					"type":        "boolean",
					"description": "When true, bypass the local review result cache.",
				},
				"no_validate_locations": map[string]any{
					"type":        "boolean",
					"description": "When true, skip verifying finding file/line locations against the diff.",
				},
			},
		},
	}
}

// generateCommitMessageTool describes the read-only commit message generator.
func generateCommitMessageTool() map[string]any {
	return map[string]any{
		"name": "generate_commit_message",
		"description": "Generate a Conventional Commits message from a unified diff or a repository's staged changes. " +
			"Read-only: never writes files or runs git commit. Returns {message}.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"diff": map[string]any{
					"type":        "string",
					"description": "Unified diff text to summarize. Optional when repo_dir is given.",
				},
				"repo_dir": map[string]any{
					"type":        "string",
					"description": "Repository path whose staged changes should be summarized. Optional when diff is given.",
				},
			},
		},
	}
}

// generatePRDescriptionTool describes the read-only PR title+description generator.
func generatePRDescriptionTool() map[string]any {
	return map[string]any{
		"name": "generate_pr_description",
		"description": "Generate a PR title and markdown description from a branch diff (auto-discovering any repository PR template). " +
			"Read-only: never writes files or creates PRs. Returns {title, body, template_path?}.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"diff": map[string]any{
					"type":        "string",
					"description": "Unified diff text to describe. Optional when repo_dir is given.",
				},
				"repo_dir": map[string]any{
					"type":        "string",
					"description": "Repository path whose branch diff and PR template should be read. Optional when diff is given.",
				},
				"base_ref": map[string]any{
					"type":        "string",
					"description": "Optional git base ref (e.g. origin/main). Defaults to pre_push.base_ref.",
				},
			},
		},
	}
}

// explainFileTool describes the read-only file explanation tool.
func explainFileTool() map[string]any {
	return map[string]any{
		"name": "explain_file",
		"description": "Explain a single file inside a repository in plain language. " +
			"Read-only: never modifies files. Returns {file, explanation}.",
		"inputSchema": map[string]any{
			"type":     "object",
			"required": []string{"file"},
			"properties": map[string]any{
				"file": map[string]any{
					"type":        "string",
					"description": "File path to explain (relative to repo_dir or absolute inside repo_dir).",
				},
				"repo_dir": map[string]any{
					"type":        "string",
					"description": "Repository path used to load config and enforce file containment (defaults to cwd).",
				},
			},
		},
	}
}

// callTool executes a tools/call request. Unknown tools and invalid
// arguments are reported as tool errors (isError: true), not transport
// errors.
func callTool(cfg config.Config, ctx context.Context, req mcpRequest) mcpResponse {
	var params struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return toolErrResp(req, err.Error())
	}
	switch params.Name {
	case "review_diff":
		return callReviewDiff(cfg, ctx, req, params.Arguments)
	case "generate_commit_message":
		return callGenerateCommitMessage(cfg, ctx, req, params.Arguments)
	case "generate_pr_description":
		return callGeneratePRDescription(cfg, ctx, req, params.Arguments)
	case "explain_file":
		return callExplainFile(cfg, ctx, req, params.Arguments)
	default:
		return toolErrResp(req, "unknown tool: "+params.Name)
	}
}

func mcpLoadConfig(fallback config.Config, repoDir string) config.Config {
	effectiveCfg := fallback
	if loaded, lerr := config.LoadForDir(repoDir); lerr == nil {
		effectiveCfg = loaded
		setLangFromConfig(effectiveCfg)
	} else {
		logf("mcp: config load for %s failed (using startup config): %v", repoDir, lerr)
	}
	return effectiveCfg
}

func toolJSONResp(req mcpRequest, v any) mcpResponse {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	return okResp(req, map[string]any{
		"content": []any{map[string]any{"type": "text", "text": string(b)}},
		"isError": false,
	})
}

func callReviewDiff(cfg config.Config, ctx context.Context, req mcpRequest, rawArgs json.RawMessage) mcpResponse {
	var args struct {
		Diff                string `json:"diff"`
		RepoDir             string `json:"repo_dir"`
		BaseRef             string `json:"base_ref"`
		NoCache             bool   `json:"no_cache"`
		NoValidateLocations bool   `json:"no_validate_locations"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolErrResp(req, err.Error())
		}
	}

	repoDir, err := resolveRepoDir(args.RepoDir)
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	effectiveCfg := mcpLoadConfig(cfg, repoDir)

	diff := []byte(args.Diff)
	if len(bytes.TrimSpace(diff)) == 0 {
		var err error
		if args.BaseRef != "" {
			if strings.HasPrefix(strings.TrimSpace(args.BaseRef), "-") {
				return toolErrResp(req, "invalid base_ref: must not start with '-'")
			}
			diff, err = git.BranchDiffDirExclude(repoDir, args.BaseRef, effectiveCfg.Global.IgnorePatterns)
		} else if args.RepoDir != "" {
			diff, err = git.StagedDiffDirExclude(repoDir, effectiveCfg.Global.IgnorePatterns)
		} else {
			diff, err = git.StagedDiffDirExclude("", effectiveCfg.Global.IgnorePatterns)
		}
		if err != nil {
			return toolErrResp(req, err.Error())
		}
	}
	if len(bytes.TrimSpace(diff)) == 0 {
		return toolErrResp(req, "no diff to review: pass diff text or a repo_dir with staged changes")
	}

	findings, err := generateReview(ctx, effectiveCfg, repoDir, diff, args.NoCache, args.NoValidateLocations, "")
	return toolJSONResp(req, buildReviewJSONOutput(findings, err))
}

func callGenerateCommitMessage(cfg config.Config, ctx context.Context, req mcpRequest, rawArgs json.RawMessage) mcpResponse {
	var args struct {
		Diff    string `json:"diff"`
		RepoDir string `json:"repo_dir"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolErrResp(req, err.Error())
		}
	}

	repoDir, err := resolveRepoDir(args.RepoDir)
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	effectiveCfg := mcpLoadConfig(cfg, repoDir)

	diff := []byte(args.Diff)
	if len(bytes.TrimSpace(diff)) == 0 {
		diff, err = diffOrFallback(effectiveCfg.Global.IgnorePatterns,
			func() ([]byte, error) { return git.StagedDiffDirExclude(repoDir, effectiveCfg.Global.IgnorePatterns) },
			func() ([]byte, error) { return git.StagedDiffDir(repoDir) },
		)
		if err != nil {
			return toolErrResp(req, err.Error())
		}
	}
	if len(bytes.TrimSpace(diff)) == 0 {
		return toolErrResp(req, "no diff to summarize: pass diff text or a repo_dir with staged changes")
	}

	callCtx, cancel := commandContext(ctx, time.Duration(effectiveCfg.Provider.TimeoutSec)*time.Second)
	defer cancel()
	msg, err := newAIClient(effectiveCfg).GenerateCommit(callCtx, effectiveCfg.Commit, diff)
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	return toolJSONResp(req, struct {
		Message string `json:"message"`
	}{Message: msg})
}

func callGeneratePRDescription(cfg config.Config, ctx context.Context, req mcpRequest, rawArgs json.RawMessage) mcpResponse {
	var args struct {
		Diff    string `json:"diff"`
		RepoDir string `json:"repo_dir"`
		BaseRef string `json:"base_ref"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolErrResp(req, err.Error())
		}
	}

	repoDir, err := resolveRepoDir(args.RepoDir)
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	effectiveCfg := mcpLoadConfig(cfg, repoDir)

	baseRef := effectiveCfg.PrePush.BaseRef
	if strings.TrimSpace(args.BaseRef) != "" {
		baseRef = strings.TrimSpace(args.BaseRef)
	}
	if strings.HasPrefix(baseRef, "-") {
		return toolErrResp(req, "invalid base_ref: must not start with '-'")
	}

	diff := []byte(args.Diff)
	if len(bytes.TrimSpace(diff)) == 0 {
		diff, err = diffOrFallback(effectiveCfg.Global.IgnorePatterns,
			func() ([]byte, error) {
				return git.BranchDiffDirExclude(repoDir, baseRef, effectiveCfg.Global.IgnorePatterns)
			},
			func() ([]byte, error) { return git.BranchDiffDir(repoDir, baseRef) },
		)
		if err != nil {
			return toolErrResp(req, err.Error())
		}
	}
	if len(bytes.TrimSpace(diff)) == 0 {
		return toolErrResp(req, "no branch diff to describe: pass diff text or a repo_dir with commits ahead of "+baseRef)
	}

	tplPath, tplBody, err := git.FindPRTemplate(repoDir, effectiveCfg.PR.TemplatePath)
	if err != nil {
		return toolErrResp(req, err.Error())
	}

	callCtx, cancel := commandContext(ctx, time.Duration(effectiveCfg.Provider.TimeoutSec)*time.Second)
	defer cancel()
	title, body, err := newAIClient(effectiveCfg).GeneratePRWithTemplate(callCtx, effectiveCfg.Commit, diff, tplBody)
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	return toolJSONResp(req, struct {
		Title        string `json:"title"`
		Body         string `json:"body"`
		TemplatePath string `json:"template_path,omitempty"`
	}{
		Title:        title,
		Body:         body,
		TemplatePath: tplPath,
	})
}

func callExplainFile(cfg config.Config, ctx context.Context, req mcpRequest, rawArgs json.RawMessage) mcpResponse {
	var args struct {
		File    string `json:"file"`
		RepoDir string `json:"repo_dir"`
	}
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolErrResp(req, err.Error())
		}
	}
	if strings.TrimSpace(args.File) == "" {
		return toolErrResp(req, "file is required")
	}

	repoDir, err := resolveRepoDir(args.RepoDir)
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	if root, rerr := git.RepoRootAt(repoDir); rerr == nil {
		repoDir = root
	}
	effectiveCfg := mcpLoadConfig(cfg, repoDir)

	filePath := args.File
	if !filepath.IsAbs(filePath) {
		filePath = filepath.Join(repoDir, filePath)
	}
	if err := validateFileInRepo(filePath, repoDir); err != nil {
		return toolErrResp(req, err.Error())
	}
	realFile, err := filepathEvalSymlinks(filePath)
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	realRepo, err := filepathEvalSymlinks(repoDir)
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	info, err := os.Stat(realFile)
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	if !info.Mode().IsRegular() {
		return toolErrResp(req, "not a regular file: "+args.File)
	}
	f, err := os.Open(realFile)
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	content, err := io.ReadAll(io.LimitReader(f, maxMCPExplainBytes))
	_ = f.Close()
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	// LimitReader may split at most one trailing multi-byte UTF-8 rune (<= 3 bytes).
	for i := 0; i < 3 && len(content) > 0 && !utf8.Valid(content); i++ {
		content = content[:len(content)-1]
	}
	if !utf8.Valid(content) {
		return toolErrResp(req, "file is not valid UTF-8 text: "+args.File)
	}
	if len(bytes.TrimSpace(content)) == 0 {
		return toolErrResp(req, "file is empty: "+args.File)
	}

	relPath, err := filepath.Rel(realRepo, realFile)
	if err != nil {
		relPath = args.File
	}
	relSlash := filepath.ToSlash(relPath)

	callCtx, cancel := commandContext(ctx, time.Duration(effectiveCfg.Provider.TimeoutSec)*time.Second)
	defer cancel()
	explanation, err := newAIClient(effectiveCfg).GenerateExplanation(callCtx, effectiveCfg.Commit, relSlash, content)
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	return toolJSONResp(req, struct {
		File        string `json:"file"`
		Explanation string `json:"explanation"`
	}{
		File:        relSlash,
		Explanation: explanation,
	})
}

func toolErrResp(req mcpRequest, msg string) mcpResponse {
	return okResp(req, map[string]any{
		"content": []any{map[string]any{"type": "text", "text": msg}},
		"isError": true,
	})
}
