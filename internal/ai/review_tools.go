package ai

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/ChenYiGeEr/stai/internal/git"
	"github.com/ChenYiGeEr/stai/internal/redact"
)

const (
	reviewToolProtocol     = 1
	reviewToolResultMax    = 32 << 10 // 32 KiB reinjection cap
	reviewToolListMax      = 50
	reviewToolFileMaxBytes = 2 << 20
)

func reviewToolDefs() []toolDef {
	return []toolDef{
		{
			Type: "function",
			Function: toolFunction{
				Name:        "file_read",
				Description: "Read a UTF-8 regular file from the selected review snapshot. Optional start_line/end_line are 1-based inclusive.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"start_line":{"type":"integer"},"end_line":{"type":"integer"}},"required":["path"]}`),
			},
		},
		{
			Type: "function",
			Function: toolFunction{
				Name:        "file_read_diff",
				Description: "Return the unified diff hunk for a path in the current review diff. Fails if the path is not in this diff.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`),
			},
		},
		{
			Type: "function",
			Function: toolFunction{
				Name:        "file_find",
				Description: "Find repository paths in the selected snapshot by slash glob. Returns at most 50 paths.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"pattern":{"type":"string"}},"required":["pattern"]}`),
			},
		},
		{
			Type: "function",
			Function: toolFunction{
				Name:        "code_search",
				Description: "Search the selected snapshot with git grep. Returns at most 50 path:line:text hits. Empty query fails.",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"query":{"type":"string"}},"required":["query"]}`),
			},
		},
	}
}

type reviewToolRuntime struct {
	tree   git.ReviewTree
	diff   []byte
	redact bool
	allow  []string
}

func (rt reviewToolRuntime) execute(name string, rawArgs json.RawMessage) string {
	args, err := decodeToolArgs(rawArgs)
	if err != nil {
		return "error: " + err.Error()
	}
	var out string
	switch name {
	case "file_read":
		out, err = rt.fileRead(args)
	case "file_read_diff":
		out, err = rt.fileReadDiff(args)
	case "file_find":
		out, err = rt.fileFind(args)
	case "code_search":
		out, err = rt.codeSearch(args)
	default:
		err = fmt.Errorf("unknown tool %q", name)
	}
	if err != nil {
		return "error: " + err.Error()
	}
	return out
}

func decodeToolArgs(raw json.RawMessage) (map[string]any, error) {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		return map[string]any{}, nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, fmt.Errorf("invalid tool arguments")
		}
		raw = json.RawMessage(s)
	}
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, fmt.Errorf("invalid tool arguments")
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, nil
}

func argString(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	default:
		return fmt.Sprint(t)
	}
}

func argInt(args map[string]any, key string) (int, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		return int(t), true
	case int:
		return t, true
	case json.Number:
		n, err := t.Int64()
		return int(n), err == nil
	case string:
		var n int
		if _, err := fmt.Sscanf(strings.TrimSpace(t), "%d", &n); err == nil {
			return n, true
		}
	}
	return 0, false
}

func (rt reviewToolRuntime) fileRead(args map[string]any) (string, error) {
	p := argString(args, "path")
	data, err := rt.tree.ReadFile(p, reviewToolFileMaxBytes)
	if err != nil {
		return "", err
	}
	text := string(data)
	start, hasStart := argInt(args, "start_line")
	end, hasEnd := argInt(args, "end_line")
	if hasStart || hasEnd {
		lines := strings.Split(text, "\n")
		if !hasStart {
			start = 1
		}
		if !hasEnd {
			end = len(lines)
		}
		if start < 1 || end < start {
			return "", fmt.Errorf("invalid line range %d..%d", start, end)
		}
		if start > len(lines) {
			return "", fmt.Errorf("start_line %d is past end of file", start)
		}
		if end > len(lines) {
			end = len(lines)
		}
		text = strings.Join(lines[start-1:end], "\n")
	}
	return text, nil
}

func (rt reviewToolRuntime) fileReadDiff(args map[string]any) (string, error) {
	p, err := git.CleanReviewPath(argString(args, "path"))
	if err != nil {
		return "", err
	}
	chunk := diffChunkForPath(rt.diff, p)
	if chunk == "" {
		return "", fmt.Errorf("path %q is not in the current review diff", p)
	}
	return chunk, nil
}

func (rt reviewToolRuntime) fileFind(args map[string]any) (string, error) {
	pattern := strings.TrimSpace(argString(args, "pattern"))
	if pattern == "" {
		return "", fmt.Errorf("pattern is empty")
	}
	if strings.HasPrefix(pattern, "-") {
		return "", fmt.Errorf("invalid pattern %q", pattern)
	}
	files, err := rt.tree.ListFiles()
	if err != nil {
		return "", err
	}
	var matched []string
	truncated := false
	for _, f := range files {
		ok, err := matchReviewGlob(pattern, f)
		if err != nil {
			return "", err
		}
		if !ok {
			continue
		}
		if len(matched) >= reviewToolListMax {
			truncated = true
			break
		}
		matched = append(matched, f)
	}
	if len(matched) == 0 {
		return "(no matching paths)", nil
	}
	out := strings.Join(matched, "\n")
	if truncated {
		out += "\n(truncated: showing first 50 paths)"
	}
	return out, nil
}

func (rt reviewToolRuntime) codeSearch(args map[string]any) (string, error) {
	query := argString(args, "query")
	lines, truncated, err := rt.tree.Grep(query, reviewToolListMax)
	if err != nil {
		return "", err
	}
	if len(lines) == 0 {
		return "(no matches)", nil
	}
	out := strings.Join(lines, "\n")
	if truncated {
		out += "\n(truncated: showing first 50 matches)"
	}
	return out, nil
}

func diffChunkForPath(diff []byte, want string) string {
	for _, chunk := range splitDiffFiles(diff) {
		for _, p := range allDiffFilePaths(chunk) {
			if p == want {
				return string(chunk)
			}
		}
		for _, p := range diffFilePaths(chunk) {
			if p == want {
				return string(chunk)
			}
		}
	}
	return ""
}

func matchReviewGlob(pattern, name string) (bool, error) {
	pattern = strings.ReplaceAll(pattern, "\\", "/")
	name = strings.ReplaceAll(name, "\\", "/")
	if !strings.Contains(pattern, "/") {
		ok, err := path.Match(pattern, path.Base(name))
		if err != nil {
			return false, err
		}
		if ok {
			return true, nil
		}
	}
	return matchGlobPath(pattern, name)
}

func matchGlobPath(pattern, name string) (bool, error) {
	return matchGlobSegs(splitGlob(pattern), splitGlob(name))
}

func splitGlob(p string) []string {
	p = strings.Trim(p, "/")
	if p == "" {
		return nil
	}
	return strings.Split(p, "/")
}

func matchGlobSegs(pat, name []string) (bool, error) {
	for len(pat) > 0 {
		if pat[0] == "**" {
			if len(pat) == 1 {
				return true, nil
			}
			for i := 0; i <= len(name); i++ {
				ok, err := matchGlobSegs(pat[1:], name[i:])
				if err != nil {
					return false, err
				}
				if ok {
					return true, nil
				}
			}
			return false, nil
		}
		if len(name) == 0 {
			return false, nil
		}
		ok, err := path.Match(pat[0], name[0])
		if err != nil {
			return false, err
		}
		if !ok {
			return false, nil
		}
		pat = pat[1:]
		name = name[1:]
	}
	return len(name) == 0, nil
}

func prepareToolResult(raw string, doRedact bool, allow []string) string {
	text := raw
	if doRedact {
		text, _ = redact.RedactText(text, redact.Options{AllowPatterns: allow})
	}
	if len(text) > reviewToolResultMax {
		text = truncateUTF8(text, reviewToolResultMax) + "\n(truncated: tool result exceeded 32 KiB)"
	}
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, "\uFFFD")
	}
	return wrapUntrustedData("tool_result", text)
}

func toolCallID(tc toolCall, i int) string {
	if strings.TrimSpace(tc.ID) != "" {
		return tc.ID
	}
	return fmt.Sprintf("call_%d", i+1)
}

func toolCallArgs(tc toolCall) json.RawMessage {
	return tc.Function.Arguments
}
