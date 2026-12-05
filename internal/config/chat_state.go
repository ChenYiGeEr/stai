package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ChatState persists user-scoped interactive chat preferences (such as the
// last model selected via `/model` in `stai chat`) separately from config.toml
// so chat model switches never mutate `stai gen` / `stai review` defaults or
// team-shared `.stai.toml` files.
type ChatState struct {
	LastModel string `json:"last_model,omitempty"`
}

// ChatStatePath returns the path to ~/.config/stai/chat-state.json.
func ChatStatePath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "stai", "chat-state.json")
}

// LoadChatState loads the persisted chat state; a missing or malformed file
// yields a zero ChatState without error so startup is never blocked.
func LoadChatState() ChatState {
	p := ChatStatePath()
	if p == "" {
		return ChatState{}
	}
	return LoadChatStateAt(p)
}

// LoadChatStateAt reads a ChatState JSON file from path.
func LoadChatStateAt(path string) ChatState {
	data, err := os.ReadFile(path)
	if err != nil {
		return ChatState{}
	}
	var s ChatState
	if err := json.Unmarshal(data, &s); err != nil {
		return ChatState{}
	}
	s.LastModel = strings.TrimSpace(s.LastModel)
	return s
}

// SaveChatState persists state to ~/.config/stai/chat-state.json atomically
// with 0600 permissions.
func SaveChatState(state ChatState) error {
	p := ChatStatePath()
	if p == "" {
		return fmt.Errorf("cannot determine home directory")
	}
	return SaveChatStateAt(p, state)
}

// SaveChatStateAt writes state atomically to path with 0600 permissions.
func SaveChatStateAt(path string, state ChatState) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(dir, ".chat-state-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// ResolveChatModel returns the effective model for `stai chat` in strict
// precedence order:
//  1. explicit CLI `-model` flag
//  2. STAI_MODEL environment variable
//  3. last model selected via `/model` in chat-state.json
//  4. `[chat] model` from config
//  5. `[provider] model` from config
func ResolveChatModel(cfg Config, cliModel, envModel, lastModel string) string {
	for _, candidate := range []string{cliModel, envModel, lastModel, cfg.Chat.Model, cfg.Provider.Model} {
		if v := strings.TrimSpace(candidate); v != "" {
			return v
		}
	}
	return ""
}
