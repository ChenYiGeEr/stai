package main

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/ChenYiGeEr/stai/internal/config"
)

func sendWizardKey(m wizardModel, key tea.KeyMsg) (wizardModel, tea.Cmd) {
	next, cmd := m.Update(key)
	return next.(wizardModel), cmd
}

func TestWizardModelHappyPathAndMasking(t *testing.T) {
	t.Setenv("STAI_BASE_URL", "")
	t.Setenv("STAI_API_KEY", "")
	t.Setenv("STAI_MODEL", "")

	listFn := func(_ context.Context, _ config.Config) ([]string, error) {
		return []string{"model-alpha", "model-beta"}, nil
	}
	m := newWizardModel(false, listFn)

	// Step 1: pick English (down + enter)
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.step != wizStepProvider || m.cfg.Global.Lang != "en" {
		t.Fatalf("after lang step: step=%v lang=%q", m.step, m.cfg.Global.Lang)
	}

	// Step 2: enter base URL and secret API key
	m.baseURLInput.SetValue("https://api.example.com/v1")
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // advances focus to apiKey
	if m.providerFocus != 1 {
		t.Fatalf("providerFocus = %d, want 1", m.providerFocus)
	}
	secret := "sk-super-secret-9876"
	m.apiKeyInput.SetValue(secret)
	// Raw secret must never appear in View()
	if strings.Contains(m.View(), secret) {
		t.Fatalf("provider View leaked raw API key:\n%s", m.View())
	}
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.step != wizStepModelLoading {
		t.Fatalf("expected wizStepModelLoading, got %v", m.step)
	}

	// Step 3: async models arrive -> select second model
	next, _ := m.Update(wizardModelsLoadedMsg{reqID: m.reqID, models: []string{"model-alpha", "model-beta"}})
	m = next.(wizardModel)
	if m.step != wizStepModelSelect {
		t.Fatalf("expected wizStepModelSelect, got %v", m.step)
	}
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyDown})
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.step != wizStepActions || m.cfg.Provider.Model != "model-beta" {
		t.Fatalf("after model step: step=%v model=%q", m.step, m.cfg.Provider.Model)
	}

	// Step 4: toggle first SourceTree action off with Space, verify count drops by 1
	totalActions := len(m.actions)
	if totalActions == 0 {
		t.Fatal("expected SourceTree actions to be populated")
	}
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{' '}})
	if got := len(m.selectedActions()); got != totalActions-1 {
		t.Fatalf("after space toggle selected=%d, want %d", got, totalActions-1)
	}
	// Press 'a' selects all again (since not all were selected), then 'a' deselects all, then 'a' selects all
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	if got := len(m.selectedActions()); got != totalActions {
		t.Fatalf("first 'a' selected=%d, want %d", got, totalActions)
	}
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	if got := len(m.selectedActions()); got != 0 {
		t.Fatalf("second 'a' selected=%d, want 0", got)
	}
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.step != wizStepSummary {
		t.Fatalf("expected wizStepSummary, got %v", m.step)
	}

	// Step 5: summary card shows masked key, never raw key
	summaryView := m.View()
	if strings.Contains(summaryView, secret) {
		t.Fatalf("summary View leaked raw API key:\n%s", summaryView)
	}
	if !strings.Contains(summaryView, "***9876") || !strings.Contains(summaryView, "model-beta") {
		t.Errorf("summary View missing masked key or model:\n%s", summaryView)
	}

	// Confirm with Enter -> sets confirmed & emits tea.Quit
	m, cmd := sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.confirmed || m.cancelled {
		t.Fatalf("expected confirmed=true cancelled=false, got %v/%v", m.confirmed, m.cancelled)
	}
	if cmd == nil {
		t.Fatal("expected tea.Quit cmd on confirm")
	}
	if _, isQuit := cmd().(tea.QuitMsg); !isQuit {
		t.Errorf("confirm did not return tea.QuitMsg")
	}
}

func TestWizardModelFallbackManualBackNavAndSkipActions(t *testing.T) {
	t.Setenv("STAI_BASE_URL", "http://localhost:11434/v1")
	t.Setenv("STAI_API_KEY", "env-key-1234")
	t.Setenv("STAI_MODEL", "qwen2.5-coder:7b")

	m := newWizardModel(true, nil)
	// Confirm zh-CN
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	// Advance past BaseURL & APIKey (leaving APIKey blank -> inherits STAI_API_KEY)
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if m.cfg.Provider.APIKey != "env-key-1234" {
		t.Fatalf("APIKey = %q, want env-key-1234", m.cfg.Provider.APIKey)
	}

	// Stale models response with wrong reqID must be ignored
	staleReqID := m.reqID + 99
	next, _ := m.Update(wizardModelsLoadedMsg{reqID: staleReqID, models: []string{"wrong-model"}})
	m = next.(wizardModel)
	if m.step != wizStepModelLoading {
		t.Fatalf("stale modelsLoadedMsg changed step to %v", m.step)
	}

	// Error response falls back to manual model input
	next, _ = m.Update(wizardModelsLoadedMsg{reqID: m.reqID, err: errors.New("connection refused")})
	m = next.(wizardModel)
	if m.step != wizStepModelManual {
		t.Fatalf("expected wizStepModelManual on error, got %v", m.step)
	}
	m.modelManualInput.SetValue("custom-coder:14b")
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	// skipActions=true jumps straight to summary with 4 total steps
	if m.step != wizStepSummary {
		t.Fatalf("skipActions=true expected wizStepSummary, got %v", m.step)
	}
	if cur, total, _ := m.stepMeta(); cur != 4 || total != 4 {
		t.Fatalf("stepMeta = (%d/%d), want (4/4)", cur, total)
	}
	if m.selectedActions() != nil {
		t.Errorf("skipActions=true expected nil selectedActions")
	}

	// Esc from summary goes back to manual model step; 'n' on summary cancels
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.step != wizStepModelManual {
		t.Fatalf("Esc from summary went to %v, want wizStepModelManual", m.step)
	}
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if !m.cancelled || m.confirmed {
		t.Fatalf("expected cancelled=true on 'n', got confirmed=%v cancelled=%v", m.confirmed, m.cancelled)
	}
}

func TestWizardModelCancelWithCtrlC(t *testing.T) {
	m := newWizardModel(false, nil)
	m, cmd := sendWizardKey(m, tea.KeyMsg{Type: tea.KeyCtrlC})
	if !m.cancelled || m.confirmed {
		t.Fatalf("ctrl+c cancelled=%v confirmed=%v", m.cancelled, m.confirmed)
	}
	if cmd == nil {
		t.Fatal("expected quit cmd on ctrl+c")
	}
	if _, isQuit := cmd().(tea.QuitMsg); !isQuit {
		t.Error("ctrl+c did not return tea.QuitMsg")
	}
}

func TestWizardModelTextInputsActuallyFocusedForTyping(t *testing.T) {
	t.Setenv("STAI_BASE_URL", "")
	t.Setenv("STAI_API_KEY", "")
	t.Setenv("STAI_MODEL", "")

	m := newWizardModel(true, nil)
	// Step 1 -> Step 2: baseURLInput must be focused and accept real key runes.
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.baseURLInput.Focused() {
		t.Fatal("baseURLInput not focused after entering provider step")
	}
	m.baseURLInput.SetValue("")
	for _, r := range "http://x" {
		m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if got := m.baseURLInput.Value(); got != "http://x" {
		t.Fatalf("typed baseURL = %q, want http://x", got)
	}

	// Enter moves focus to apiKeyInput, which must accept real key runes.
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	if !m.apiKeyInput.Focused() {
		t.Fatal("apiKeyInput not focused after advancing from baseURL")
	}
	for _, r := range "sk-1234" {
		m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if got := m.apiKeyInput.Value(); got != "sk-1234" {
		t.Fatalf("typed apiKey = %q, want sk-1234", got)
	}

	// Submit provider -> press 'm' to enter manual model input, which must be focused.
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter})
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'m'}})
	if m.step != wizStepModelManual || !m.modelManualInput.Focused() {
		t.Fatalf("manual model step=%v focused=%v", m.step, m.modelManualInput.Focused())
	}
	m.modelManualInput.SetValue("")
	for _, r := range "my-model" {
		m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	if got := m.modelManualInput.Value(); got != "my-model" {
		t.Fatalf("typed model = %q, want my-model", got)
	}
}

func TestWizardModelBackNavigationAndResize(t *testing.T) {
	t.Setenv("STAI_BASE_URL", "")
	t.Setenv("STAI_API_KEY", "")
	t.Setenv("STAI_MODEL", "")

	m := newWizardModel(false, nil)
	// WindowSizeMsg updates widths safely
	next, _ := m.Update(tea.WindowSizeMsg{Width: 96, Height: 28})
	m = next.(wizardModel)
	if m.width != 96 {
		t.Fatalf("width = %d, want 96", m.width)
	}

	// Walk forward to summary via model list
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // lang -> provider
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // url -> key
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // key -> loading
	next, _ = m.Update(wizardModelsLoadedMsg{reqID: m.reqID, models: []string{"m1", "m2"}})
	m = next.(wizardModel)
	// Press 'm' -> manual, then Esc -> back to modelSelect
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'m'}})
	if m.step != wizStepModelManual {
		t.Fatalf("expected wizStepModelManual, got %v", m.step)
	}
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if m.step != wizStepModelSelect {
		t.Fatalf("Esc from manual with loaded models -> %v, want wizStepModelSelect", m.step)
	}
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // model -> actions
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEnter}) // actions -> summary

	// Walk all the way back with Esc: summary -> actions -> modelSelect -> provider -> lang
	for _, want := range []wizardStep{wizStepActions, wizStepModelSelect, wizStepProvider, wizStepLang} {
		m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEsc})
		if m.step != want {
			t.Fatalf("Esc back step = %v, want %v", m.step, want)
		}
		if m.View() == "" {
			t.Errorf("empty View on step %v", m.step)
		}
	}
	// Esc on step 1 cancels cleanly
	m, _ = sendWizardKey(m, tea.KeyMsg{Type: tea.KeyEsc})
	if !m.cancelled {
		t.Error("expected Esc on step 1 to cancel wizard")
	}
}
