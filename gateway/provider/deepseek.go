package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"gateway/internal/config"
)

type DeepSeekAdapter struct {
	name       string
	baseURL    string
	apiKey     string
	modelMetas []config.ModelConfig
	httpClient *http.Client
}

func NewDeepSeekAdapter(cfg config.ProviderConfig) *DeepSeekAdapter {
	return &DeepSeekAdapter{
		name: cfg.Name, baseURL: strings.TrimRight(cfg.BaseURL, "/"),
		apiKey: cfg.APIKey, modelMetas: cfg.Models,
		httpClient: &http.Client{Timeout: time.Duration(cfg.Timeout) * time.Second},
	}
}

func (a *DeepSeekAdapter) Name() string { return a.name }
func (a *DeepSeekAdapter) Models() []string {
	names := make([]string, len(a.modelMetas))
	for i, m := range a.modelMetas {
		names[i] = m.Name
	}
	return names
}

func (a *DeepSeekAdapter) Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error) {
	body, _ := json.Marshal(map[string]any{"model": req.Model, "messages": req.Messages})
	httpReq, _ := http.NewRequestWithContext(ctx, "POST", a.baseURL+"/chat/completions", strings.NewReader(string(body)))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("DeepSeek 请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("DeepSeek 返回 %d: %s", resp.StatusCode, string(errBody))
	}
	return parseChatResponse(resp.Body)
}

func (a *DeepSeekAdapter) ChatStream(ctx context.Context, req *ChatRequest) (<-chan *StreamChunk, error) {
	body, _ := json.Marshal(map[string]any{"model": req.Model, "messages": req.Messages, "stream": true})
	httpReq, _ := http.NewRequestWithContext(ctx, "POST", a.baseURL+"/chat/completions", strings.NewReader(string(body)))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("DeepSeek 流式请求失败: %w", err)
	}
	ch := make(chan *StreamChunk, 10)
	go readSSE(ctx, resp, ch)
	return ch, nil
}