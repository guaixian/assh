package ai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

type Provider struct {
	Protocol    string  `json:"protocol"` // openai | anthropic
	BaseURL     string  `json:"baseUrl"`
	APIKey      string  `json:"-"`
	Model       string  `json:"model"`
	Temperature float64 `json:"temperature"`
	MaxTokens   int     `json:"maxTokens"`
}

type ToolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type ToolCall struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON text
}

type Message struct {
	Role       string     `json:"role"` // system | user | assistant | tool
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"toolCalls,omitempty"`
	ToolCallID string     `json:"toolCallId,omitempty"`
	Name       string     `json:"name,omitempty"`
}

type Turn struct {
	Content   string
	ToolCalls []ToolCall
	Finish    string
	PromptTok int
	OutputTok int
	CachedTok int
}

func (p Provider) endpoint() (string, error) {
	base := strings.TrimRight(strings.TrimSpace(p.BaseURL), "/")
	if base == "" {
		if p.Protocol == "anthropic" {
			base = "https://api.anthropic.com/v1"
		} else {
			base = "https://api.openai.com/v1"
		}
	}
	switch p.Protocol {
	case "anthropic":
		if strings.HasSuffix(base, "/messages") {
			return base, nil
		}
		return base + "/messages", nil
	default:
		if strings.HasSuffix(base, "/chat/completions") {
			return base, nil
		}
		return base + "/chat/completions", nil
	}
}

func (p Provider) client() *http.Client {
	return &http.Client{Timeout: 5 * time.Minute}
}

// Stream sends one turn and calls onDelta for text as it arrives.
func (p Provider) Stream(ctx context.Context, msgs []Message, tools []ToolDef, onDelta func(string)) (Turn, error) {
	if p.Protocol == "anthropic" {
		return p.streamAnthropic(ctx, msgs, tools, onDelta)
	}
	return p.streamOpenAI(ctx, msgs, tools, onDelta)
}

func (p Provider) streamOpenAI(ctx context.Context, msgs []Message, tools []ToolDef, onDelta func(string)) (Turn, error) {
	url, err := p.endpoint()
	if err != nil {
		return Turn{}, err
	}
	body := map[string]any{
		"model":       p.Model,
		"messages":    openAIMessages(msgs),
		"stream":      true,
		"temperature": p.Temperature,
	}
	if p.MaxTokens > 0 {
		body["max_tokens"] = p.MaxTokens
	}
	if len(tools) > 0 {
		body["tools"] = openAITools(tools)
		body["tool_choice"] = "auto"
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(raw))
	if err != nil {
		return Turn{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	resp, err := p.client().Do(req)
	if err != nil {
		return Turn{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return Turn{}, fmt.Errorf("provider %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	var t Turn
	if strings.Contains(resp.Header.Get("Content-Type"), "application/json") {
		// Gateway ignored stream:true and answered with plain JSON.
		var raw struct {
			Choices []struct {
				Message struct {
					Content   string `json:"content"`
					Reasoning string `json:"reasoning_content"`
					ToolCalls []struct {
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage struct {
				PromptTokens     int `json:"prompt_tokens"`
				CompletionTokens int `json:"completion_tokens"`
			} `json:"usage"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&raw); err != nil {
			return t, err
		}
		t.PromptTok, t.OutputTok = raw.Usage.PromptTokens, raw.Usage.CompletionTokens
		if len(raw.Choices) > 0 {
			m := raw.Choices[0].Message
			t.Content = m.Content
			if t.Content == "" {
				t.Content = m.Reasoning
			}
			t.Finish = raw.Choices[0].FinishReason
			for _, tc := range m.ToolCalls {
				t.ToolCalls = append(t.ToolCalls, ToolCall{ID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments})
			}
		}
		if t.Content != "" && onDelta != nil {
			onDelta(t.Content)
		}
		return t, nil
	}
	reasoning := ""
	type acc struct {
		id, name, args string
	}
	calls := map[int]*acc{}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var ev struct {
			Choices []struct {
				Delta struct {
					Content   string `json:"content"`
					Reasoning string `json:"reasoning_content"`
					ToolCalls []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage struct {
				PromptTokens        int `json:"prompt_tokens"`
				CompletionTokens    int `json:"completion_tokens"`
				PromptTokensDetails struct {
					CachedTokens int `json:"cached_tokens"`
				} `json:"prompt_tokens_details"`
			} `json:"usage"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			continue
		}
		if ev.Error != nil {
			return t, errors.New(ev.Error.Message)
		}
		if ev.Usage.PromptTokens > 0 {
			t.PromptTok, t.OutputTok = ev.Usage.PromptTokens, ev.Usage.CompletionTokens
			t.CachedTok = ev.Usage.PromptTokensDetails.CachedTokens
		}
		for _, ch := range ev.Choices {
			if ch.Delta.Reasoning != "" {
				reasoning += ch.Delta.Reasoning
			}
			if ch.Delta.Content != "" {
				t.Content += ch.Delta.Content
				if onDelta != nil {
					onDelta(ch.Delta.Content)
				}
			}
			if ch.FinishReason != "" {
				t.Finish = ch.FinishReason
			}
			for _, tc := range ch.Delta.ToolCalls {
				a := calls[tc.Index]
				if a == nil {
					a = &acc{}
					calls[tc.Index] = a
				}
				if tc.ID != "" {
					a.id = tc.ID
				}
				if tc.Function.Name != "" {
					a.name += tc.Function.Name
				}
				a.args += tc.Function.Arguments
			}
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return t, err
	}
	idx := make([]int, 0, len(calls))
	for i := range calls {
		idx = append(idx, i)
	}
	sort.Ints(idx)
	for _, i := range idx {
		if a := calls[i]; a != nil && a.name != "" {
			t.ToolCalls = append(t.ToolCalls, ToolCall{ID: a.id, Name: a.name, Arguments: a.args})
		}
	}
	if t.Content == "" && reasoning != "" && len(t.ToolCalls) == 0 {
		// Some reasoning models stream everything as reasoning_content.
		t.Content = reasoning
		if onDelta != nil {
			onDelta(reasoning)
		}
	}
	return t, nil
}

func openAIMessages(msgs []Message) []map[string]any {
	out := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == "tool" {
			out = append(out, map[string]any{"role": "tool", "tool_call_id": m.ToolCallID, "content": m.Content})
			continue
		}
		mm := map[string]any{"role": m.Role, "content": m.Content}
		if len(m.ToolCalls) > 0 {
			var tcs []map[string]any
			for _, tc := range m.ToolCalls {
				tcs = append(tcs, map[string]any{
					"id": tc.ID, "type": "function",
					"function": map[string]any{"name": tc.Name, "arguments": tc.Arguments},
				})
			}
			mm["tool_calls"] = tcs
			if m.Content == "" {
				mm["content"] = nil
			}
		}
		out = append(out, mm)
	}
	return out
}

func openAITools(tools []ToolDef) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for _, t := range tools {
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name": t.Name, "description": t.Description, "parameters": t.Parameters,
			},
		})
	}
	return out
}

// --- Anthropic Messages protocol ---

func (p Provider) streamAnthropic(ctx context.Context, msgs []Message, tools []ToolDef, onDelta func(string)) (Turn, error) {
	url, err := p.endpoint()
	if err != nil {
		return Turn{}, err
	}
	system, out := anthropicMessages(msgs)
	body := map[string]any{
		"model":      p.Model,
		"messages":   out,
		"stream":     true,
		"max_tokens": p.MaxTokens,
	}
	if body["max_tokens"] == 0 || body["max_tokens"] == nil {
		body["max_tokens"] = 4096
	}
	if system != "" {
		body["system"] = system
	}
	if p.Temperature > 0 {
		body["temperature"] = p.Temperature
	}
	if len(tools) > 0 {
		var tt []map[string]any
		for _, t := range tools {
			tt = append(tt, map[string]any{"name": t.Name, "description": t.Description, "input_schema": t.Parameters})
		}
		body["tools"] = tt
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(raw))
	if err != nil {
		return Turn{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", p.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")
	resp, err := p.client().Do(req)
	if err != nil {
		return Turn{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return Turn{}, fmt.Errorf("provider %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	var t Turn
	type block struct {
		typ, id, name string
		json          strings.Builder
	}
	blocks := map[int]*block{}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 8<<20)
	event := ""
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "event:") {
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		var ev struct {
			Type         string `json:"type"`
			Index        int    `json:"index"`
			ContentBlock struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content_block"`
			Delta struct {
				Type        string `json:"type"`
				Text        string `json:"text"`
				PartialJSON string `json:"partial_json"`
				StopReason  string `json:"stop_reason"`
			} `json:"delta"`
			Usage struct {
				InputTokens          int `json:"input_tokens"`
				OutputTokens         int `json:"output_tokens"`
				CacheReadInputTokens int `json:"cache_read_input_tokens"`
			} `json:"usage"`
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(payload), &ev); err != nil {
			continue
		}
		switch ev.Type {
		case "content_block_start":
			b := &block{typ: ev.ContentBlock.Type, id: ev.ContentBlock.ID, name: ev.ContentBlock.Name}
			blocks[ev.Index] = b
		case "content_block_delta":
			b := blocks[ev.Index]
			if b == nil {
				b = &block{typ: "text"}
				blocks[ev.Index] = b
			}
			if ev.Delta.Type == "text_delta" || ev.Delta.Text != "" {
				b.typ = "text"
				if ev.Delta.Text != "" {
					b.json.WriteString(ev.Delta.Text)
					t.Content += ev.Delta.Text
					if onDelta != nil {
						onDelta(ev.Delta.Text)
					}
				}
			}
			if ev.Delta.PartialJSON != "" {
				b.typ = "tool_use"
				b.json.WriteString(ev.Delta.PartialJSON)
			}
		case "message_delta":
			if ev.Delta.StopReason != "" {
				t.Finish = ev.Delta.StopReason
			}
			if ev.Usage.OutputTokens > 0 {
				t.OutputTok = ev.Usage.OutputTokens
			}
		case "message_start":
			if ev.Usage.InputTokens > 0 {
				t.PromptTok = ev.Usage.InputTokens
			}
			if ev.Usage.CacheReadInputTokens > 0 {
				t.CachedTok = ev.Usage.CacheReadInputTokens
			}
		case "error":
			if ev.Error.Message != "" {
				return t, errors.New(ev.Error.Message)
			}
		}
		_ = event
	}
	if err := sc.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return t, err
	}
	for i := 0; i < len(blocks); i++ {
		b := blocks[i]
		if b != nil && b.typ == "tool_use" {
			args := b.json.String()
			if strings.TrimSpace(args) == "" {
				args = "{}"
			}
			t.ToolCalls = append(t.ToolCalls, ToolCall{ID: b.id, Name: b.name, Arguments: args})
		}
	}
	return t, nil
}

func anthropicMessages(msgs []Message) (string, []map[string]any) {
	system := ""
	var out []map[string]any
	var pendingTool []map[string]any
	flush := func() {
		if len(pendingTool) > 0 {
			out = append(out, map[string]any{"role": "user", "content": pendingTool})
			pendingTool = nil
		}
	}
	for _, m := range msgs {
		switch m.Role {
		case "system":
			if system != "" {
				system += "\n\n"
			}
			system += m.Content
		case "tool":
			pendingTool = append(pendingTool, map[string]any{
				"type": "tool_result", "tool_use_id": m.ToolCallID, "content": m.Content,
			})
			continue
		case "assistant":
			flush()
			content := []map[string]any{}
			if m.Content != "" {
				content = append(content, map[string]any{"type": "text", "text": m.Content})
			}
			for _, tc := range m.ToolCalls {
				var input any = map[string]any{}
				_ = json.Unmarshal([]byte(tc.Arguments), &input)
				content = append(content, map[string]any{"type": "tool_use", "id": tc.ID, "name": tc.Name, "input": input})
			}
			if len(content) == 0 {
				continue
			}
			out = append(out, map[string]any{"role": "assistant", "content": content})
		default:
			flush()
			out = append(out, map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": m.Content}}})
		}
	}
	flush()
	return system, out
}
