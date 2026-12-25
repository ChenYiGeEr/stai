package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/ChenYiGeEr/stai/internal/config"
	"github.com/ChenYiGeEr/stai/internal/git"
)

// readOnlyToolAnnotations marks every stai MCP tool as strictly read-only and
// non-destructive per the MCP tool-annotations specification so MCP clients
// (Claude Code, Cursor, etc.) can recognize them as safe to run without
// prompting for write approval.
func readOnlyToolAnnotations() map[string]any {
	return map[string]any{
		"readOnlyHint":    true,
		"destructiveHint": false,
		"idempotentHint":  true,
		"openWorldHint":   true,
	}
}

// mcpTools returns the complete read-only MCP tool catalog.
func mcpTools() []any {
	return []any{
		reviewDiffTool(),
		generateCommitMessageTool(),
		generatePRDescriptionTool(),
		explainFileTool(),
	}
}

// reviewDiffTool describes the read-only diff review tool.
func reviewDiffTool() map[string]any {
	return map[string]any{
		"name": "review_diff",
		"description": "Review a git diff with stai's AI review. " +
			"Pass diff text directly, or a repo_dir to review its staged changes (or branch changes when base_ref is set). " +
			"Read-only: never modifies the worktree, index, or review manifest. Returns {complete, error, findings[]}.",
		"annotations": readOnlyToolAnnotations(),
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
		"annotations": readOnlyToolAnnotations(),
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
		"annotations": readOnlyToolAnnotations(),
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
		"annotations": readOnlyToolAnnotations(),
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

	customDiff := len(bytes.TrimSpace([]byte(args.Diff))) > 0
	diff := []byte(args.Diff)
	snapshotKind, snapshotRev := "", ""
	fromGit := false
	reviewBranch := false
	if !customDiff {
		fromGit = true
		var err error
		if args.BaseRef != "" {
			if strings.HasPrefix(strings.TrimSpace(args.BaseRef), "-") {
				return toolErrResp(req, "invalid base_ref: must not start with '-'")
			}
			reviewBranch = true
			diff, err = git.BranchDiffDirExclude(repoDir, args.BaseRef, effectiveCfg.Global.IgnorePatterns)
			snapshotKind = "head"
		} else if args.RepoDir != "" {
			diff, err = git.StagedDiffDirExclude(repoDir, effectiveCfg.Global.IgnorePatterns)
			snapshotKind = "index"
		} else {
			diff, err = git.StagedDiffDirExclude("", effectiveCfg.Global.IgnorePatterns)
			snapshotKind = "index"
		}
		if err != nil {
			return toolErrResp(req, err.Error())
		}
	}
	if len(bytes.TrimSpace(diff)) == 0 {
		if fromGit && mcpReviewDiffEmptyOK(repoDir, args.BaseRef, reviewBranch, effectiveCfg.Global.IgnorePatterns) {
			return toolJSONResp(req, buildReviewJSONOutput(nil, nil))
		}
		return toolErrResp(req, "no diff to review: pass diff text or a repo_dir with staged changes")
	}

	agent := !customDiff && effectiveCfg.Review.Agent && snapshotKind != ""
	findings, _, err := generateReviewDetailed(ctx, effectiveCfg, repoDir, diff, args.NoCache, args.NoValidateLocations, "", agent, snapshotKind, snapshotRev, nil)
	return toolJSONResp(req, buildReviewJSONOutput(findings, err))
}

// mcpReviewDiffEmptyOK reports whether an empty filtered git diff should be a
// successful empty review. It matches CLI review / review-branch: ignore-only
// changes succeed with no findings, and a branch with no commits ahead of
// base_ref also succeeds. A truly empty staging area stays an error.
func mcpReviewDiffEmptyOK(repoDir, baseRef string, reviewBranch bool, exclude []string) bool {
	if len(exclude) > 0 {
		var raw []byte
		var err error
		if reviewBranch {
			raw, err = git.BranchDiffDir(repoDir, baseRef)
		} else {
			raw, err = git.StagedDiffDir(repoDir)
		}
		// Match CLI review: a failed unfiltered recheck is ignored, then the
		// empty-diff decision continues (branch success, staged error).
		if err == nil && len(bytes.TrimSpace(raw)) > 0 {
			return true
		}
	}
	return reviewBranch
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

	relSlash, content, err := readRepoTextFile(args.File, repoDir, maxExplainFileBytes)
	if err != nil {
		return toolErrResp(req, err.Error())
	}
	if len(bytes.TrimSpace(content)) == 0 {
		return toolErrResp(req, "file is empty: "+args.File)
	}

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
