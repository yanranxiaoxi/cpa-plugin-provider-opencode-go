package main

import (
	"cmp"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	abi "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func (c client) get(k credential, path string, out any) error {
	var r api.HTTPResponse
	if err := c.call(abi.MethodHostHTTPDo, c.request(gateway+path, k, nil), &r); err != nil {
		return err
	}
	if err := status(r.StatusCode, r.Headers, r.Body); err != nil {
		return err
	}
	if json.Unmarshal(r.Body, out) != nil {
		return errors.New("OpenCode Go 响应格式异常")
	}
	return nil
}

type goModel struct {
	ID, Name, Description, Type, Status string
	Created                             int64
	OwnedBy                             string `json:"owned_by"`
	Modalities                          struct{ Input, Output []string }
	Capabilities                        struct {
		Tools       struct{ Supported bool }
		Reasoning   reasoning
		Structured  bool `json:"structured_output"`
		Temperature bool `json:"temperature"`
		TopP        bool `json:"top_p"`
		TopK        bool `json:"top_k"`
	}
	Limit struct{ Context, Input, Output int64 }
	Go    struct {
		Training bool
		Regions  bool `json:"limited_regions"`
	}
}

type reasoning struct {
	Supported, Toggle bool
	Effort            []string
	Budget            *struct{ Min, Max int }
}

func (r reasoning) thinking() *api.ThinkingSupport {
	if !r.Supported {
		return nil
	}
	t := &api.ThinkingSupport{ZeroAllowed: r.Toggle}
	for _, v := range r.Effort {
		if v == "none" {
			t.ZeroAllowed = true
		} else if v != "" && !slices.Contains(t.Levels, v) {
			t.Levels = append(t.Levels, v)
		}
	}
	// Named levels take precedence; a budget is only used on its own.
	if len(t.Levels) == 0 && r.Budget != nil {
		t.Min, t.Max = max(0, r.Budget.Min), max(0, r.Budget.Max)
	}
	return t
}

// modalities reduces MIME types to the names CPA uses.
func modalities(types []string) []string {
	var out []string
	for _, v := range types {
		name, _, _ := strings.Cut(v, "/")
		if name == "application" {
			name = "pdf"
		}
		if name != "" && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func (m goModel) info() api.ModelInfo {
	var params []string
	for _, p := range []struct {
		name string
		ok   bool
	}{
		{"tools", m.Capabilities.Tools.Supported}, {"reasoning", m.Capabilities.Reasoning.Supported},
		{"structured_outputs", m.Capabilities.Structured}, {"temperature", m.Capabilities.Temperature},
		{"top_p", m.Capabilities.TopP}, {"top_k", m.Capabilities.TopK},
	} {
		if p.ok {
			params = append(params, p.name)
		}
	}
	desc := strings.TrimSpace(m.Description)
	add := func(s string) { desc = strings.TrimSpace(desc + " " + s) }
	if m.Status != "" {
		add("[" + m.Status + "]")
	}
	if m.Go.Training {
		add("[请求可能用于训练]")
	}
	if m.Go.Regions {
		add("[部分地区不可用]")
	}
	return api.ModelInfo{
		ID: m.ID, Name: m.ID, DisplayName: cmp.Or(m.Name, m.ID), Description: desc,
		Object: "model", Type: provider, Created: m.Created, OwnedBy: cmp.Or(m.OwnedBy, "opencode"),
		ContextLength: max(0, m.Limit.Context), InputTokenLimit: max(0, m.Limit.Input),
		MaxCompletionTokens: max(0, m.Limit.Output), OutputTokenLimit: max(0, m.Limit.Output),
		SupportedGenerationMethods: []string{"chat", "responses", "messages"},
		SupportedInputModalities:   modalities(m.Modalities.Input), SupportedOutputModalities: []string{"text"},
		SupportedParameters: params, Thinking: m.Capabilities.Reasoning.thinking(),
	}
}

func (c client) models(k credential) (api.ModelResponse, error) {
	out := api.ModelResponse{Provider: provider, Models: []api.ModelInfo{}}
	var catalog struct{ Data []goModel }
	if err := c.get(k, "/v1/models", &catalog); err != nil {
		return out, err
	}
	seen := map[string]bool{}
	for _, m := range catalog.Data {
		// OpenCode serves its free tier ("-free") only to its own client.
		if m.ID == "" || seen[m.ID] || m.Type != "chat" || !slices.Contains(m.Modalities.Output, "text") ||
			m.Status == "deprecated" || strings.HasSuffix(m.ID, "-free") {
			continue
		}
		seen[m.ID] = true
		out.Models = append(out.Models, m.info())
	}
	if len(out.Models) == 0 {
		return out, errors.New("OpenCode Go 未返回可用的对话模型")
	}
	return out, nil
}

type usageWindow struct {
	Status  string
	Percent *float64
	Reset   string `json:"resetsAt"`
}

func (w usageWindow) reset() time.Time {
	t, _ := time.Parse(time.RFC3339, w.Reset)
	return t
}

type usage struct{ Rolling, Weekly, Monthly *usageWindow }

func (c client) readUsage(k credential) (usage, error) {
	var out struct{ Usage *usage }
	if err := c.get(k, "/v1/usage", &out); err != nil {
		return usage{}, err
	}
	if out.Usage == nil {
		return usage{}, errors.New("OpenCode Go 未返回额度信息")
	}
	return *out.Usage, nil
}

func (c client) quota(k credential) (api.QuotaFetchResponse, error) {
	var out api.QuotaFetchResponse
	if k.Disabled {
		return out, errors.New("OpenCode Go 凭据已禁用")
	}
	u, err := c.readUsage(k)
	if err != nil {
		return out, err
	}
	group := api.QuotaGroup{DisplayName: "套餐共享额度"}
	for _, w := range []struct {
		window, label string
		data          *usageWindow
	}{{"5h", "5 小时", u.Rolling}, {"weekly", "每周", u.Weekly}, {"monthly", "每月", u.Monthly}} {
		if w.data == nil || w.data.Percent == nil {
			continue
		}
		used := min(100, max(0, *w.data.Percent))
		b := api.QuotaBucket{Window: w.window, RemainingFraction: (100 - used) / 100, Description: w.label}
		if w.data.Status == "rate-limited" {
			b.RemainingFraction = 0
			b.Description += " · 已用尽"
		}
		if t := w.data.reset(); !t.IsZero() {
			b.ResetTime = t.UTC().Format(time.RFC3339)
		}
		group.Buckets = append(group.Buckets, b)
	}
	if len(group.Buckets) == 0 {
		return out, errors.New("OpenCode Go 未返回可用的额度窗口")
	}
	out.Subscription = &api.QuotaSubscription{Plan: display, TierName: display, TierID: provider}
	if k.OrgName != "" {
		out.Subscription.Plan += " · " + k.OrgName
	}
	out.Groups = []api.QuotaGroup{group}
	return out, nil
}

// upstreamError turns a used-up allowance into a credential-wide cooldown. A
// 429 alone may be a provider limit, so the usage endpoint decides.
func (c client) upstreamError(k credential, code int, h http.Header, body []byte) error {
	err := status(code, h, body)
	if code != http.StatusTooManyRequests {
		return err
	}
	u, e := c.readUsage(k)
	if e != nil {
		return err
	}
	var until time.Time
	exhausted := false
	for _, w := range []*usageWindow{u.Rolling, u.Weekly, u.Monthly} {
		if w == nil || w.Status != "rate-limited" {
			continue
		}
		exhausted = true
		if t := w.reset(); t.After(until) {
			until = t
		}
	}
	if !exhausted {
		return err
	}
	q := abi.NewError("credential_quota", "OpenCode Go 套餐额度已用尽", 429)
	q.Retryable = true
	if d := time.Until(until); d > 0 {
		q.RetryAfterSeconds = int(math.Ceil(d.Seconds()))
	}
	return q
}
