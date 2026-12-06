package provider

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"gateway/internal/config"
)

type OpenAIAdapter struct {
	name       string
	baseURL    string
	apiKey     string
	modelMetas []config.ModelConfig
	httpClient *http.Client
}

func NewOpenAIAdapter(cfg config.ProviderConfig) *OpenAIAdapter {
	return &OpenAIAdapter{
		name:       cfg.Name,
		baseURL:    strings.TrimRight(cfg.BaseURL, "/"),
		apiKey:     cfg.APIKey,
		modelMetas: cfg.Models,
		httpClient: &http.Client{Timeout: time.Duration(cfg.Timeout) * time.Second},
	}
}

func (a *OpenAIAdapter) Name() string { return a.name }
func (a *OpenAIAdapter) Models() []string {
	names := make([]string, len(a.modelMetas))
	for i, m := range a.modelMetas {
		names[i] = m.Name
	}
	return names
}

func (a *OpenAIAdapter) Chat(ctx context.Context, req *ChatRequest) (*ChatResponse, error) {
	body, _ := a.buildBody(req, false)
	httpReq, _ := http.NewRequestWithContext(ctx, "POST", a.baseURL+"/chat/completions", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("OpenAI 请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("OpenAI 返回 %d: %s", resp.StatusCode, string(errBody))
	}
	return parseChatResponse(resp.Body)
}

func (a *OpenAIAdapter) ChatStream(ctx context.Context, req *ChatRequest) (<-chan *StreamChunk, error) {
	body, _ := a.buildBody(req, true)
	httpReq, _ := http.NewRequestWithContext(ctx, "POST", a.baseURL+"/chat/completions", bytes.NewReader(body))
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+a.apiKey)
	resp, err := a.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("OpenAI 流式请求失败: %w", err)
	}
	ch := make(chan *StreamChunk, 10)
	go readSSE(ctx, resp, ch)
	return ch, nil
}

func (a *OpenAIAdapter) buildBody(req *ChatRequest, stream bool) ([]byte, error) {
	body := map[string]any{"model": req.Model, "messages": req.Messages, "stream": stream}
	if req.Temperature > 0 {
		body["temperature"] = req.Temperature
	}
	if req.MaxTokens > 0 {
		body["max_tokens"] = req.MaxTokens
	}
	return json.Marshal(body)
}

// ===== shared =====

func parseChatResponse(body io.Reader) (*ChatResponse, error) {
	var result struct {
		ID, Object, Model string
		Choices           []struct {
			Message      struct{ Content string }
			FinishReason string `json:"finish_reason"`
		}
		Usage struct {
			PromptTokens, CompletionTokens, TotalTokens int
		}
	}
	if err := json.NewDecoder(body).Decode(&result); err != nil {
		return nil, fmt.Errorf("解析响应失败: %w", err)
	}
	if len(result.Choices) == 0 {
		return nil, fmt.Errorf("返回空 choices")
	}
	return &ChatResponse{
		ID: result.ID, Object: result.Object, Model: result.Model,
		Content: result.Choices[0].Message.Content,
		FinishReason: result.Choices[0].FinishReason,
		PromptTokens: result.Usage.PromptTokens, CompletionTokens: result.Usage.CompletionTokens,
		TotalTokens: result.Usage.TotalTokens,
	}, nil
}

func readSSE(ctx context.Context, resp *http.Response, ch chan *StreamChunk) {
	defer close(ch)
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	for {
		select {
		case <-ctx.Done():
			ch <- &StreamChunk{Error: ctx.Err()}
			return
		default:
		}
		line, err := reader.ReadString('\n')
		if err != nil {
			if err != io.EOF {
				ch <- &StreamChunk{Error: err}
			}
			ch <- &StreamChunk{Done: true}
			return
		}
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			ch <- &StreamChunk{Done: true}
			return
		}
		var chunk struct {
			Choices []struct {
				Delta struct{ Content string }
			}
		}
		if json.Unmarshal([]byte(data), &chunk) == nil && len(chunk.Choices) > 0 {
			if c := chunk.Choices[0].Delta.Content; c != "" {
				ch <- &StreamChunk{Content: c}
			}
		}
	}
}