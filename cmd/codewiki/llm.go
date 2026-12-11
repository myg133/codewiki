package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type tokenLimit struct {
	MaxTokens           int `json:"max_tokens,omitempty"`
	MaxCompletionTokens int `json:"max_completion_tokens,omitempty"`
}

func (l tokenLimit) parameter() (string, int, error) {
	switch {
	case l.MaxTokens > 0 && l.MaxCompletionTokens > 0:
		return "", 0, errors.New("max_tokens 和 max_completion_tokens 同时配置，请选择其中一个")
	case l.MaxTokens > 0:
		return "max_tokens", l.MaxTokens, nil
	case l.MaxCompletionTokens > 0:
		return "max_completion_tokens", l.MaxCompletionTokens, nil
	default:
		return "", 0, nil
	}
}

type LLMConfig struct {
	Provider    string `json:"provider,omitempty"`
	BaseURL     string `json:"base_url,omitempty"`
	Model       string `json:"model,omitempty"`
	Concurrency int    `json:"concurrency,omitempty"`
	tokenLimit
	Temperature float64 `json:"temperature"`
	Language    string  `json:"language,omitempty"`
}

var providerPresets = map[string]struct{ baseURL, model string }{
	"deepseek": {"https://api.deepseek.com/v1", "deepseek-chat"},
	"openai":   {"https://api.openai.com/v1", "gpt-4o-mini"},
	"zhipu":    {"https://open.bigmodel.cn/api/paas/v4", "glm-4-flash"},
	"moonshot": {"https://api.moonshot.cn/v1", "moonshot-v1-8k"},
	"qwen":     {"https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen-plus"},
	"ollama":   {"http://localhost:11434/v1", "qwen2.5-coder:7b"},
	"lmstudio": {"http://localhost:1234/v1", "local-model"},
}

func defaultLLMConfig() LLMConfig {
	return LLMConfig{
		Provider:    "deepseek",
		BaseURL:     providerPresets["deepseek"].baseURL,
		Model:       providerPresets["deepseek"].model,
		Concurrency: 3,
		Temperature: 1,
		Language:    "zh",
	}
}

func userConfigDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ".codewiki"
	}
	return filepath.Join(home, ".codewiki")
}

func llmConfigPath() string { return filepath.Join(userConfigDir(), "config.json") }
func credsPath() string     { return filepath.Join(userConfigDir(), "credentials.json") }

func loadLLMConfig() LLMConfig {
	cfg := defaultLLMConfig()
	if b, err := os.ReadFile(llmConfigPath()); err == nil {
		onDisk := LLMConfig{Temperature: cfg.Temperature}
		if json.Unmarshal(b, &onDisk) == nil {
			if onDisk.Provider != "" {
				cfg.Provider = onDisk.Provider
			}
			if onDisk.BaseURL != "" {
				cfg.BaseURL = onDisk.BaseURL
			}
			if onDisk.Model != "" {
				cfg.Model = onDisk.Model
			}
			if onDisk.Concurrency > 0 {
				cfg.Concurrency = onDisk.Concurrency
			}
			cfg.MaxTokens = maxInt(0, onDisk.MaxTokens)
			cfg.MaxCompletionTokens = maxInt(0, onDisk.MaxCompletionTokens)
			if onDisk.Temperature >= 0 {
				cfg.Temperature = onDisk.Temperature
			}
			if onDisk.Language != "" {
				cfg.Language = onDisk.Language
			}
		}
	}
	return cfg
}

func saveLLMConfig(cfg LLMConfig) error {
	if err := os.MkdirAll(userConfigDir(), 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(llmConfigPath(), append(b, '\n'), 0o644)
}

func resolveAPIKey(provider string) string {
	var names []string
	switch strings.ToLower(provider) {
	case "deepseek":
		names = []string{"CODEWIKI_API_KEY", "DEEPSEEK_API_KEY"}
	case "openai":
		names = []string{"CODEWIKI_API_KEY", "OPENAI_API_KEY"}
	case "zhipu":
		names = []string{"CODEWIKI_API_KEY", "ZHIPUAI_API_KEY", "ZHIPU_API_KEY"}
	case "moonshot":
		names = []string{"CODEWIKI_API_KEY", "MOONSHOT_API_KEY"}
	case "qwen":
		names = []string{"CODEWIKI_API_KEY", "DASHSCOPE_API_KEY"}
	default:
		names = []string{"CODEWIKI_API_KEY", "OPENAI_API_KEY"}
	}
	for _, n := range names {
		if v := strings.TrimSpace(os.Getenv(n)); v != "" {
			return v
		}
	}

	if b, err := os.ReadFile(credsPath()); err == nil {
		var creds map[string]string
		if json.Unmarshal(b, &creds) == nil {
			if v := creds[strings.ToLower(provider)]; v != "" {
				return v
			}
			if v := creds["default"]; v != "" {
				return v
			}
		}
	}
	return ""
}

func saveAPIKey(provider, key string) error {
	if err := os.MkdirAll(userConfigDir(), 0o755); err != nil {
		return err
	}
	creds := map[string]string{}
	if b, err := os.ReadFile(credsPath()); err == nil {
		_ = json.Unmarshal(b, &creds)
	}
	creds[strings.ToLower(provider)] = key
	b, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}

	return os.WriteFile(credsPath(), append(b, '\n'), 0o600)
}

type chatMessage struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type ToolDef struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}

type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
	tokenLimit
	Stream     bool      `json:"stream"`
	Tools      []ToolDef `json:"tools,omitempty"`
	ToolChoice string    `json:"tool_choice,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`

			ReasoningContent string     `json:"reasoning_content"`
			ToolCalls        []ToolCall `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

type LLMClient struct {
	cfg    LLMConfig
	apiKey string
	http   *http.Client
}

func newLLMClient(cfg LLMConfig, apiKey string) *LLMClient {
	return &LLMClient{
		cfg:    cfg,
		apiKey: apiKey,
		http:   &http.Client{Timeout: 180 * time.Second},
	}
}

func (c *LLMClient) Complete(system, user string) (string, int, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt*attempt) * 2 * time.Second)
		}
		out, tokens, retryable, err := c.completeOnce(system, user)
		if err == nil {
			return out, tokens, nil
		}
		lastErr = err
		if !retryable {
			return "", 0, err
		}
	}
	return "", 0, fmt.Errorf("重试 3 次仍失败: %w", lastErr)
}

func (c *LLMClient) chatPayload(messages []chatMessage, tools []ToolDef) ([]byte, error) {
	if _, _, err := c.cfg.tokenLimit.parameter(); err != nil {
		return nil, err
	}
	body := chatRequest{
		Model:       c.cfg.Model,
		Messages:    messages,
		Temperature: c.cfg.Temperature,
		tokenLimit:  c.cfg.tokenLimit,
		Tools:       tools,
	}
	if len(tools) > 0 {
		body.ToolChoice = "auto"
	}
	return json.Marshal(body)
}

func (c *LLMClient) completeOnce(system, user string) (string, int, bool, error) {
	buf, err := c.chatPayload([]chatMessage{{Role: "system", Content: system}, {Role: "user", Content: user}}, nil)
	if err != nil {
		return "", 0, false, err
	}

	url := strings.TrimSuffix(c.cfg.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequest("POST", url, bytes.NewReader(buf))
	if err != nil {
		return "", 0, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return "", 0, true, fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))

	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		return "", 0, true, fmt.Errorf("服务端 %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return "", 0, false, errors.New("认证失败：API key 无效或权限不足")
	}
	if resp.StatusCode != 200 {
		return "", 0, false, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}

	var parsed chatResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return "", 0, false, fmt.Errorf("响应不是合法 JSON: %w", err)
	}
	if parsed.Error != nil {
		return "", 0, false, errors.New(parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return "", 0, false, errors.New("响应中没有 choices")
	}
	msg := parsed.Choices[0].Message
	if strings.TrimSpace(msg.Content) == "" {

		if strings.TrimSpace(msg.ReasoningContent) != "" {
			return "", 0, false, errors.New("模型只返回了思考过程（reasoning_content），没有正文。请检查模型的响应上限")
		}
		return "", 0, false, errors.New("模型返回了空内容")
	}
	return msg.Content, parsed.Usage.TotalTokens, false, nil
}

type ChatResult struct {
	Content   string
	ToolCalls []ToolCall
	Tokens    int
}

func (c *LLMClient) ChatWithTools(msgs []chatMessage, tools []ToolDef) (*ChatResult, error) {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt*attempt) * 2 * time.Second)
		}
		res, retryable, err := c.chatOnce(msgs, tools)
		if err == nil {
			return res, nil
		}
		lastErr = err
		if !retryable {
			return nil, err
		}
	}
	return nil, fmt.Errorf("重试 3 次仍失败: %w", lastErr)
}

func (c *LLMClient) chatOnce(msgs []chatMessage, tools []ToolDef) (*ChatResult, bool, error) {
	buf, err := c.chatPayload(msgs, tools)
	if err != nil {
		return nil, false, err
	}

	url := strings.TrimSuffix(c.cfg.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequest("POST", url, bytes.NewReader(buf))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, true, fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))

	if resp.StatusCode == 429 || resp.StatusCode >= 500 {
		return nil, true, fmt.Errorf("服务端 %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, false, errors.New("认证失败：API key 无效或权限不足")
	}
	if resp.StatusCode != 200 {
		return nil, false, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(string(raw), 300))
	}

	var parsed chatResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, false, fmt.Errorf("响应不是合法 JSON: %w", err)
	}
	if parsed.Error != nil {
		return nil, false, errors.New(parsed.Error.Message)
	}
	if len(parsed.Choices) == 0 {
		return nil, false, errors.New("响应中没有 choices")
	}
	msg := parsed.Choices[0].Message
	return &ChatResult{
		Content:   msg.Content,
		ToolCalls: msg.ToolCalls,
		Tokens:    parsed.Usage.TotalTokens,
	}, false, nil
}

func (c *LLMClient) Ping() error {
	_, _, err := c.Complete("You are a health check. Reply with: ok", "ok")
	return err
}
