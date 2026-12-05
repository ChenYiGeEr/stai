package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpdateFileKeyPreservesCommentsAndValidates(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	initial := `# top comment
[global]
# lang comment
lang = "zh-CN"

[review]
# strict = false
cache = true # keep inline note
`
	if err := os.WriteFile(path, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	// 1. Replace active key
	if err := UpdateFileKey(path, "global", "lang", `"en"`); err != nil {
		t.Fatalf("update active key: %v", err)
	}
	// 2. Uncomment commented key
	if err := UpdateFileKey(path, "review", "strict", "true"); err != nil {
		t.Fatalf("uncomment key: %v", err)
	}
	// 3. Insert new key into existing section
	if err := UpdateFileKey(path, "review", "model", `"gpt-4o"`); err != nil {
		t.Fatalf("insert key: %v", err)
	}
	// 3.5. Replace active key with inline trailing comment — comment must survive
	if err := UpdateFileKey(path, "review", "cache", "false"); err != nil {
		t.Fatalf("update key with inline comment: %v", err)
	}
	// 4. Append new section
	if err := UpdateFileKey(path, "chat", "max_history", "30"); err != nil {
		t.Fatalf("append section: %v", err)
	}

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.Contains(text, "# top comment") || !strings.Contains(text, "# lang comment") || !strings.Contains(text, "cache = false # keep inline note") {
		t.Errorf("comments were lost:\n%s", text)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("perm = %o, want 0600", perm)
	}

	cfg := Default()
	if err := loadFile(&cfg, path); err != nil {
		t.Fatalf("reload updated file: %v", err)
	}
	if cfg.Global.Lang != "en" || !cfg.Review.Strict || cfg.Review.Model != "gpt-4o" || cfg.Chat.MaxHistory != 30 {
		t.Fatalf("unexpected reloaded config: lang=%q strict=%v revModel=%q maxHist=%d",
			cfg.Global.Lang, cfg.Review.Strict, cfg.Review.Model, cfg.Chat.MaxHistory)
	}

	// 5. Invalid value must fail validation and leave file untouched
	if err := UpdateFileKey(path, "chat", "max_history", "0"); err == nil {
		t.Fatal("expected max_history=0 to fail validation")
	}
	after, _ := os.ReadFile(path)
	if string(after) != text {
		t.Errorf("file changed after failed validation")
	}
}

func TestChatStatePersistenceAndPrecedence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat-state.json")
	if err := SaveChatStateAt(path, ChatState{LastModel: "model-A"}); err != nil {
		t.Fatalf("SaveChatStateAt: %v", err)
	}
	loaded := LoadChatStateAt(path)
	if loaded.LastModel != "model-A" {
		t.Fatalf("LastModel = %q, want model-A", loaded.LastModel)
	}

	cfg := Default()
	cfg.Provider.Model = "provider-model"
	cfg.Chat.Model = "chat-cfg-model"

	if got := ResolveChatModel(cfg, "cli-model", "env-model", "last-model"); got != "cli-model" {
		t.Errorf("cli precedence got %q", got)
	}
	if got := ResolveChatModel(cfg, "", "env-model", "last-model"); got != "env-model" {
		t.Errorf("env precedence got %q", got)
	}
	if got := ResolveChatModel(cfg, "", "", "last-model"); got != "last-model" {
		t.Errorf("last-model precedence got %q", got)
	}
	if got := ResolveChatModel(cfg, "", "", ""); got != "chat-cfg-model" {
		t.Errorf("chat.model precedence got %q", got)
	}
	cfg.Chat.Model = ""
	if got := ResolveChatModel(cfg, "", "", ""); got != "provider-model" {
		t.Errorf("provider.model fallback got %q", got)
	}

	// Reasoning effort persistence & precedence
	if err := SaveChatStateAt(path, ChatState{LastModel: "model-A", LastEffort: "high"}); err != nil {
		t.Fatalf("SaveChatStateAt effort: %v", err)
	}
	loaded2 := LoadChatStateAt(path)
	if loaded2.LastModel != "model-A" || loaded2.LastEffort != "high" {
		t.Fatalf("loaded2 = %+v", loaded2)
	}
	cfg.Chat.ReasoningEffort = "high"
	if got := ResolveChatEffort(cfg, "low", "medium", "off"); got != "low" {
		t.Errorf("cli effort precedence got %q", got)
	}
	if got := ResolveChatEffort(cfg, "", "medium", "off"); got != "medium" {
		t.Errorf("env effort precedence got %q", got)
	}
	if got := ResolveChatEffort(cfg, "", "", "off"); got != "off" {
		t.Errorf("explicit lastEffort=off must override config high, got %q", got)
	}
	if got := ResolveChatEffort(cfg, "", "", ""); got != "high" {
		t.Errorf("config effort fallback got %q", got)
	}
	cfg.Chat.ReasoningEffort = ""
	if got := ResolveChatEffort(cfg, "", "", ""); got != "off" {
		t.Errorf("default effort got %q", got)
	}
	if _, ok := NormalizeReasoningEffort("ultra"); ok {
		t.Errorf("expected 'ultra' to be rejected")
	}
}
