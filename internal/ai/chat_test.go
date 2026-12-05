package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestExtractGitCommands(t *testing.T) {
	reply := strings.Join([]string{
		"You can undo that commit safely:",
		"```bash",
		"# revert the bad commit",
		"$ git revert abc1234",
		"git status",
		"git revert abc1234",
		"```",
		"Or run `!git log -n 5`.",
	}, "\n")

	cmds := ExtractGitCommands(reply)
	if len(cmds) != 2 || cmds[0] != "git revert abc1234" || cmds[1] != "git status" {
		t.Fatalf("ExtractGitCommands fenced = %#v", cmds)
	}

	inline := "Just run `git reset --soft HEAD~1` and then `!git status`."
	cmds2 := ExtractGitCommands(inline)
	if len(cmds2) != 2 || cmds2[0] != "git reset --soft HEAD~1" || cmds2[1] != "git status" {
		t.Fatalf("ExtractGitCommands inline = %#v", cmds2)
	}
}

func TestChatConversationRedactsAndStreams(t *testing.T) {
	fakeTok := "ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789"
	var seenBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req chatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, m := range req.Messages {
			seenBody += m.Content + "\n"
		}
		if req.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Run \"}}]}\n\n"))
			_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"`git status`\"}}]}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply("Use `git revert HEAD`"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "model-1", time.Minute)
	c.SetModel("model-2")
	if c.Model() != "model-2" {
		t.Fatalf("Model() = %q, want model-2", c.Model())
	}

	var streamed strings.Builder
	sys := ChatSystemPrompt("Branch: main", true)
	got, err := c.ChatConversation(context.Background(), sys, []ChatTurn{
		{Role: "user", Content: "my token is " + fakeTok},
	}, func(delta string) {
		streamed.WriteString(delta)
	})
	if err != nil {
		t.Fatalf("ChatConversation stream: %v", err)
	}
	if got != "Run `git status`" || streamed.String() != "Run `git status`" {
		t.Fatalf("got=%q streamed=%q", got, streamed.String())
	}
	if strings.Contains(seenBody, fakeTok) || !strings.Contains(seenBody, "<REDACTED:GITHUB_TOKEN>") {
		t.Errorf("secret redaction failed in ChatConversation:\n%s", seenBody)
	}
}

func TestChatReasoningEffortPayload(t *testing.T) {
	var seenPayloads []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		seenPayloads = append(seenPayloads, raw)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reply("ok"))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "", "model-1", time.Minute)
	c.SetReasoningEffort("off")
	if _, err := c.ChatConversation(context.Background(), "sys", []ChatTurn{{Role: "user", Content: "hi"}}, nil); err != nil {
		t.Fatal(err)
	}
	c.SetReasoningEffort("high")
	if _, err := c.ChatConversation(context.Background(), "sys", []ChatTurn{{Role: "user", Content: "hi"}}, nil); err != nil {
		t.Fatal(err)
	}

	if len(seenPayloads) != 2 {
		t.Fatalf("got %d payloads, want 2", len(seenPayloads))
	}
	if _, exists := seenPayloads[0]["reasoning_effort"]; exists {
		t.Errorf("reasoning_effort should be omitted when off, got %v", seenPayloads[0]["reasoning_effort"])
	}
	if got := seenPayloads[1]["reasoning_effort"]; got != "high" {
		t.Errorf("reasoning_effort = %v, want high", got)
	}
}
