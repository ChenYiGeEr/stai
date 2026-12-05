package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ChenYiGeEr/stai/internal/config"
)

type settingKind int

const (
	settingString settingKind = iota
	settingSecret
	settingBool
	settingInt
	settingFloat
	settingEnum
)

type chatSettingItem struct {
	Section string
	Key     string
	Kind    settingKind
	Options []string
	DescKey string
	Get     func(config.Config) string
}

func chatSettingItems() []chatSettingItem {
	optFloat := func(p *float64) string {
		if p == nil {
			return ""
		}
		return strconv.FormatFloat(*p, 'f', -1, 64)
	}
	return []chatSettingItem{
		{
			Section: "global", Key: "lang", Kind: settingEnum, Options: []string{"zh-CN", "en"},
			DescKey: "chat_setting_desc_global_lang",
			Get:     func(c config.Config) string { return c.Global.Lang },
		},
		{
			Section: "provider", Key: "base_url", Kind: settingString,
			DescKey: "chat_setting_desc_provider_base_url",
			Get:     func(c config.Config) string { return c.Provider.BaseURL },
		},
		{
			Section: "provider", Key: "api_key", Kind: settingSecret,
			DescKey: "chat_setting_desc_provider_api_key",
			Get:     func(c config.Config) string { return c.Provider.APIKey },
		},
		{
			Section: "provider", Key: "model", Kind: settingString,
			DescKey: "chat_setting_desc_provider_model",
			Get:     func(c config.Config) string { return c.Provider.Model },
		},
		{
			Section: "provider", Key: "timeout_seconds", Kind: settingInt,
			DescKey: "chat_setting_desc_provider_timeout",
			Get:     func(c config.Config) string { return strconv.Itoa(c.Provider.TimeoutSec) },
		},
		{
			Section: "provider", Key: "temperature", Kind: settingFloat,
			DescKey: "chat_setting_desc_provider_temperature",
			Get:     func(c config.Config) string { return strconv.FormatFloat(c.Provider.Temperature, 'f', -1, 64) },
		},
		{
			Section: "chat", Key: "model", Kind: settingString,
			DescKey: "chat_setting_desc_chat_model",
			Get:     func(c config.Config) string { return c.Chat.Model },
		},
		{
			Section: "chat", Key: "temperature", Kind: settingFloat,
			DescKey: "chat_setting_desc_chat_temperature",
			Get:     func(c config.Config) string { return optFloat(c.Chat.Temperature) },
		},
		{
			Section: "chat", Key: "max_history", Kind: settingInt,
			DescKey: "chat_setting_desc_chat_max_history",
			Get:     func(c config.Config) string { return strconv.Itoa(c.Chat.MaxHistory) },
		},
		{
			Section: "chat", Key: "reasoning_effort", Kind: settingEnum, Options: []string{"off", "low", "medium", "high"},
			DescKey: "chat_setting_desc_chat_reasoning_effort",
			Get: func(c config.Config) string {
				if norm, ok := config.NormalizeReasoningEffort(c.Chat.ReasoningEffort); ok {
					return norm
				}
				return "off"
			},
		},
		{
			Section: "review", Key: "model", Kind: settingString,
			DescKey: "chat_setting_desc_review_model",
			Get:     func(c config.Config) string { return c.Review.Model },
		},
		{
			Section: "review", Key: "strict", Kind: settingBool,
			DescKey: "chat_setting_desc_review_strict",
			Get:     func(c config.Config) string { return strconv.FormatBool(c.Review.Strict) },
		},
		{
			Section: "review", Key: "suggest_fixes", Kind: settingBool,
			DescKey: "chat_setting_desc_review_suggest_fixes",
			Get:     func(c config.Config) string { return strconv.FormatBool(c.Review.SuggestFixes) },
		},
		{
			Section: "review", Key: "deterministic", Kind: settingBool,
			DescKey: "chat_setting_desc_review_deterministic",
			Get:     func(c config.Config) string { return strconv.FormatBool(c.Review.Deterministic) },
		},
		{
			Section: "review", Key: "cache", Kind: settingBool,
			DescKey: "chat_setting_desc_review_cache",
			Get:     func(c config.Config) string { return strconv.FormatBool(c.Review.Cache) },
		},
		{
			Section: "pre_push", Key: "base_ref", Kind: settingString,
			DescKey: "chat_setting_desc_pre_push_base_ref",
			Get:     func(c config.Config) string { return c.PrePush.BaseRef },
		},
		{
			Section: "pre_push", Key: "strict", Kind: settingBool,
			DescKey: "chat_setting_desc_pre_push_strict",
			Get:     func(c config.Config) string { return strconv.FormatBool(c.PrePush.Strict) },
		},
		{
			Section: "security", Key: "redact_secrets", Kind: settingBool,
			DescKey: "chat_setting_desc_security_redact_secrets",
			Get:     func(c config.Config) string { return strconv.FormatBool(c.Security.RedactSecrets) },
		},
	}
}

// formatSettingTOML validates user input for item and converts it into a
// valid TOML literal string plus a display-safe string (masking secrets).
func formatSettingTOML(item chatSettingItem, raw string) (tomlLit, display string, err error) {
	v := strings.TrimSpace(raw)
	switch item.Kind {
	case settingString:
		if hasControlChars(v) {
			return "", "", fmt.Errorf("value must not contain control characters")
		}
		return strconv.Quote(v), strconv.Quote(v), nil
	case settingSecret:
		if hasControlChars(v) {
			return "", "", fmt.Errorf("value must not contain control characters")
		}
		return strconv.Quote(v), maskKey(v), nil
	case settingBool:
		b, perr := strconv.ParseBool(strings.ToLower(v))
		if perr != nil {
			return "", "", fmt.Errorf("expected true or false, got %q", v)
		}
		s := strconv.FormatBool(b)
		return s, s, nil
	case settingInt:
		n, perr := strconv.Atoi(v)
		if perr != nil {
			return "", "", fmt.Errorf("expected integer, got %q", v)
		}
		s := strconv.Itoa(n)
		return s, s, nil
	case settingFloat:
		f, perr := strconv.ParseFloat(v, 64)
		if perr != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return "", "", fmt.Errorf("expected finite number, got %q", v)
		}
		s := strconv.FormatFloat(f, 'f', -1, 64)
		if !strings.ContainsAny(s, ".eE") {
			s += ".0"
		}
		return s, s, nil
	case settingEnum:
		for _, opt := range item.Options {
			if v == opt {
				return strconv.Quote(v), strconv.Quote(v), nil
			}
		}
		return "", "", fmt.Errorf("expected one of [%s], got %q", strings.Join(item.Options, ", "), v)
	default:
		return "", "", fmt.Errorf("unsupported setting kind")
	}
}

func hasControlChars(s string) bool {
	if !utf8.ValidString(s) {
		return true
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func displaySettingValue(item chatSettingItem, cfg config.Config) string {
	val := item.Get(cfg)
	if item.Kind == settingSecret {
		return maskKey(val)
	}
	if val == "" {
		return "(inherit)"
	}
	return val
}
