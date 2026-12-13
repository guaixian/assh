package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// ModelInfo is one model a provider lists. The settings page shows the id
// and, when the provider gives one, a friendlier display name.
type ModelInfo struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	OwnedBy string `json:"ownedBy,omitempty"`
}

// FetchModels asks the provider for its model list, so the settings page can
// offer a choice instead of asking the user to type a model id from memory.
// It accepts the values typed into the form; an empty key falls back to the
// key already saved on this machine.
func FetchModels(protocol, baseURL, apiKey string) ([]ModelInfo, error) {
	protocol = strings.TrimSpace(protocol)
	baseURL = strings.TrimSpace(baseURL)
	apiKey = strings.TrimSpace(apiKey)
	if protocol == "" {
		protocol = "openai"
	}
	if baseURL == "" {
		if protocol == "anthropic" {
			baseURL = "https://api.anthropic.com/v1"
		} else {
			baseURL = "https://api.openai.com/v1"
		}
	}
	baseURL = strings.TrimRight(baseURL, "/")
	for _, tail := range []string{"/chat/completions", "/messages"} {
		baseURL = strings.TrimSuffix(baseURL, tail)
	}
	url := baseURL + "/models"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	if protocol == "anthropic" {
		req.Header.Set("x-api-key", apiKey)
		req.Header.Set("anthropic-version", "2023-06-01")
	} else {
		if apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+apiKey)
		}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("无法连接 %s：%w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("%s 返回 %s", url, resp.Status)
	}
	var body struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
			OwnedBy     string `json:"owned_by"`
		} `json:"data"`
		Models []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("解析模型列表失败：%w", err)
	}
	seen := map[string]bool{}
	out := []ModelInfo{}
	for _, m := range body.Data {
		if m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		name := m.DisplayName
		if name == "" {
			name = m.ID
		}
		out = append(out, ModelInfo{ID: m.ID, Name: name, OwnedBy: m.OwnedBy})
	}
	for _, m := range body.Models {
		if m.ID == "" || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		name := m.DisplayName
		if name == "" {
			name = m.ID
		}
		out = append(out, ModelInfo{ID: m.ID, Name: name})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("接口没有返回模型，请检查地址与 Key")
	}
	return out, nil
}
