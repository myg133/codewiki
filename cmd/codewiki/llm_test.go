package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestTemperatureConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("USERPROFILE", home)
	t.Setenv("HOME", home)
	if got := loadLLMConfig().Temperature; got != 1 {
		t.Fatalf("default temperature = %g, want 1", got)
	}
	if err := os.MkdirAll(userConfigDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(llmConfigPath(), []byte(`{"language":"en"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := loadLLMConfig().Temperature; got != 1 {
		t.Fatalf("temperature with field omitted = %g, want 1", got)
	}
	for _, value := range []float64{0.3, 0, 1} {
		if code := cmdConfig([]string{"-temperature", strconv.FormatFloat(value, 'g', -1, 64)}); code != 0 {
			t.Fatalf("config returned %d", code)
		}
		if got := loadLLMConfig().Temperature; got != value {
			t.Fatalf("saved temperature = %g, want %g", got, value)
		}
	}
}

func TestConfiguredTokenLimit(t *testing.T) {
	for _, tc := range []struct {
		name       string
		configJSON string
		flag       string
		wantName   string
		wantValue  int
	}{
		{"no config", "", "", "", 0},
		{"model only", `{"model":"gpt-6"}`, "", "", 0},
		{"legacy config", `{"max_tokens":123}`, "", "max_tokens", 123},
		{"completion config", `{"max_completion_tokens":456}`, "", "max_completion_tokens", 456},
		{"inactive legacy field", `{"max_tokens":0,"max_completion_tokens":456}`, "", "max_completion_tokens", 456},
		{"switch to completion", `{"max_tokens":7000}`, "-max-completion-tokens", "max_completion_tokens", 9000},
		{"switch to legacy", `{"max_completion_tokens":8000}`, "-max-tokens", "max_tokens", 9000},
		{"underscore flag", "", "-max_completion_tokens", "max_completion_tokens", 9000},
		{"repair conflict", `{"max_tokens":7000,"max_completion_tokens":8000}`, "-max-tokens", "max_tokens", 9000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("USERPROFILE", home)
			t.Setenv("HOME", home)
			if tc.configJSON != "" {
				if err := os.MkdirAll(userConfigDir(), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(llmConfigPath(), []byte(tc.configJSON), 0o644); err != nil {
					t.Fatal(err)
				}
			}

			check := func(fields map[string]json.RawMessage) {
				t.Helper()
				for _, key := range []string{"max_tokens", "max_completion_tokens"} {
					if key == tc.wantName {
						if got := string(fields[key]); got != strconv.Itoa(tc.wantValue) {
							t.Errorf("%s = %q, want %d", key, got, tc.wantValue)
						}
					} else if _, ok := fields[key]; ok {
						t.Errorf("unexpected %s", key)
					}
				}
			}
			if tc.flag != "" {
				if code := cmdConfig([]string{tc.flag, strconv.Itoa(tc.wantValue)}); code != 0 {
					t.Fatalf("config returned %d", code)
				}
				data, err := os.ReadFile(llmConfigPath())
				if err != nil {
					t.Fatal(err)
				}
				var saved map[string]json.RawMessage
				if err := json.Unmarshal(data, &saved); err != nil {
					t.Fatal(err)
				}
				check(saved)
			}

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]json.RawMessage
				if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
					t.Error(err)
				}
				check(body)
				fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
			}))
			defer server.Close()

			cfg := loadLLMConfig()
			cfg.BaseURL = server.URL
			client := newLLMClient(cfg, "")
			if _, _, err := client.Complete("system", "user"); err != nil {
				t.Fatal(err)
			}
			if _, err := client.ChatWithTools([]chatMessage{{Role: "user", Content: "user"}}, analysisTools()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestConflictingTokenLimits(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("sent a request with conflicting token limits")
	}))
	defer server.Close()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cfg := defaultLLMConfig()
	cfg.BaseURL = server.URL
	cfg.tokenLimit = tokenLimit{MaxTokens: 100, MaxCompletionTokens: 200}
	if err := saveLLMConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if code := cmdConfig([]string{"-json"}); code != 2 {
		t.Fatalf("config returned %d, want 2", code)
	}
	client := newLLMClient(loadLLMConfig(), "")
	_, _, completeErr := client.Complete("system", "user")
	_, toolsErr := client.ChatWithTools(nil, analysisTools())
	for _, err := range []error{completeErr, toolsErr} {
		if err == nil || !strings.Contains(err.Error(), "max_tokens") || !strings.Contains(err.Error(), "max_completion_tokens") {
			t.Errorf("expected a token limit conflict, got %v", err)
		}
	}
}

func TestAnalyzeKeepsConfiguredLimitDuringSummary(t *testing.T) {
	const limit = 137
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		if got := string(body["max_completion_tokens"]); got != strconv.Itoa(limit) || body["max_tokens"] != nil {
			t.Errorf("max_completion_tokens = %q, max_tokens = %s", got, body["max_tokens"])
		}
		if body["tools"] != nil {
			// Leave the exploration unfinished to exercise the summary request.
			fmt.Fprint(w, `{"choices":[{"message":{"content":"observations"}}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"{\"domains\":[{\"name\":\"orders\"}]}"}}]}`)
	}))
	defer server.Close()
	root := t.TempDir()
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	t.Setenv("CODEWIKI_API_KEY", "local-test")
	cfg := defaultLLMConfig()
	cfg.BaseURL = server.URL
	cfg.MaxCompletionTokens = limit
	if err := saveLLMConfig(cfg); err != nil {
		t.Fatal(err)
	}
	facts := filepath.Join(root, "facts.json")
	if err := os.WriteFile(facts, []byte(`{"schema":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := cmdAnalyze([]string{"-root", root, "-facts", facts, "-max-rounds", "1"}); code != 0 {
		t.Fatalf("analyze returned %d", code)
	}
}
