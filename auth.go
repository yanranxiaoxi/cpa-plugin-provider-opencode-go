package main

import (
	"cmp"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	abi "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

const (
	console = "https://opencode.ai/console"
	// clientID is the public device-flow client of the OpenCode sign-in page.
	clientID = "opencode-cli"
)

// credential holds either a device login (access and refresh token) or a
// personal or service account API key.
type credential struct {
	Note          string `json:"note,omitempty"`
	Type          string `json:"type"`
	AuthKind      string `json:"auth_kind,omitempty"`
	OAuthProvider string `json:"oauth_provider,omitempty"`
	Key           string `json:"api_key,omitempty"`
	Access        string `json:"access_token,omitempty"`
	Refresh       string `json:"refresh_token,omitempty"`
	Expires       string `json:"expired,omitempty"`
	UID           string `json:"uid,omitempty"`
	Email         string `json:"email,omitempty"`
	Org           string `json:"org_id,omitempty"`
	OrgName       string `json:"org_name,omitempty"`
	Disabled      bool   `json:"disabled,omitempty"`
	Prefix        string `json:"prefix,omitempty"`
	Proxy         string `json:"proxy_url,omitempty"`
}

func printable(s string) bool {
	return s != "" && len(s) <= 16384 && strings.IndexFunc(s, func(r rune) bool { return r < 33 || r > 126 }) < 0
}

func parse(raw []byte) (credential, error) {
	var k credential
	if json.Unmarshal(raw, &k) != nil || k.Type != provider || (k.OAuthProvider != "" && k.OAuthProvider != provider) ||
		!printable(k.token()) || (k.Org != "" && !printable(k.Org)) {
		return credential{}, errors.New("无效的 OpenCode Go 认证文件")
	}
	return k, nil
}

func (k credential) token() string { return cmp.Or(k.Key, k.Access) }

func (k credential) auth(raw []byte, name string) api.AuthData {
	// Tokens rotate, so a device login is identified by its user and workspace.
	seed := "key:" + k.Key
	if k.Key == "" {
		seed = "user:" + cmp.Or(k.UID, k.Email, k.Refresh, k.Access) + "\x00" + k.Org
	}
	sum := sha256.Sum256([]byte(seed))
	id := fmt.Sprintf("%s-%x", provider, sum[:10])
	if name == "" {
		name = id + ".json"
	}
	meta := object{"note": k.Note, "auth_kind": "oauth", "oauth_provider": provider}
	if k.Email != "" {
		meta["email"] = k.Email
	}
	a := api.AuthData{
		ID: id, FileName: name, Provider: provider, Label: cmp.Or(k.Email, display+" · "+id[len(id)-6:]),
		Prefix: k.Prefix, ProxyURL: k.Proxy, Disabled: k.Disabled, StorageJSON: raw,
		Metadata: meta, Attributes: map[string]string{"auth_provider": provider},
	}
	if k.Key == "" {
		meta["access_token"] = k.Access
		if k.Expires != "" {
			meta["expired"] = k.Expires
		}
		if !k.Disabled && printable(k.Refresh) {
			meta["refresh_token"] = k.Refresh
			expiry, _ := time.Parse(time.RFC3339, k.Expires)
			scheduleRefresh(&a, time.Now(), expiry)
		}
	}
	return a
}

// CPA clears NextRefreshAfter on success and then checks the earlier of
// last+interval and expiry-interval. Half the TTL maximizes that window.
func scheduleRefresh(a *api.AuthData, now, expiry time.Time) {
	ttl := max(time.Duration(0), expiry.Sub(now))
	interval := max(time.Second, ttl/2)
	a.Attributes["refresh_interval"] = interval.String()
	a.NextRefreshAfter = now.Add(max(interval, ttl-5*time.Minute))
}

type tokenReply struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
	TTL     int64  `json:"expires_in"`
	Org     string `json:"org_id"`
	Error   string `json:"error"`
}

func (t tokenReply) expires() string {
	return time.Now().Add(time.Duration(t.TTL) * time.Second).UTC().Format(time.RFC3339)
}

func (c client) token(fields object) (tokenReply, int, error) {
	fields["client_id"] = clientID
	body, _ := json.Marshal(fields)
	var res api.HTTPResponse
	if err := c.call(abi.MethodHostHTTPDo, c.request(console+"/auth/device/token", credential{}, body), &res); err != nil {
		return tokenReply{}, 0, err
	}
	var out tokenReply
	_ = json.Unmarshal(res.Body, &out)
	return out, res.StatusCode, nil
}

// refresh renews a device login, or checks that an API key still works.
func (c client) refresh(k credential, raw []byte) (api.AuthData, error) {
	if k.Disabled {
		return api.AuthData{}, errors.New("OpenCode Go 凭据已禁用")
	}
	if k.Key != "" || k.Refresh == "" {
		if _, err := c.readUsage(k); err != nil {
			return api.AuthData{}, err
		}
		return k.auth(raw, ""), nil
	}
	out, code, err := c.token(object{"grant_type": "refresh_token", "refresh_token": k.Refresh})
	if err != nil {
		return api.AuthData{}, err
	}
	if code != 200 || !printable(out.Access) || out.TTL <= 0 {
		if code == 400 || code == 401 || code == 403 {
			return api.AuthData{}, abi.NewError("invalid_grant", "OpenCode 登录已失效，请重新授权", 401)
		}
		e := abi.NewError("refresh_failed", fmt.Sprintf("OpenCode 续期失败（HTTP %d）", code), 502)
		e.Retryable = true
		return api.AuthData{}, e
	}
	k.Access, k.Expires = out.Access, out.expires()
	if out.Refresh != "" {
		k.Refresh = out.Refresh
	}
	// Keep fields owned by CPA or added by the user.
	doc := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return api.AuthData{}, err
	}
	for key, v := range map[string]string{"access_token": k.Access, "refresh_token": k.Refresh, "expired": k.Expires} {
		doc[key], _ = json.Marshal(v)
	}
	if raw, err = json.Marshal(doc); err != nil {
		return api.AuthData{}, err
	}
	return k.auth(raw, ""), nil
}

type device struct {
	code          string
	expires, next time.Time
	interval      time.Duration
	busy          bool
}

func (s *service) start(c client) (any, error) {
	body, _ := json.Marshal(object{"client_id": clientID, "supports_org_scope": true})
	var res api.HTTPResponse
	if err := c.call(abi.MethodHostHTTPDo, c.request(console+"/auth/device/code", credential{}, body), &res); err != nil {
		return nil, err
	}
	if err := status(res.StatusCode, res.Headers, res.Body); err != nil {
		return nil, err
	}
	var data struct {
		Code     string `json:"device_code"`
		UserCode string `json:"user_code"`
		Link     string `json:"verification_uri"`
		TTL      int    `json:"expires_in"`
		Interval int    `json:"interval"`
	}
	if json.Unmarshal(res.Body, &data) != nil || data.Code == "" || data.UserCode == "" || data.TTL < 1 || data.TTL > 3600 || data.Interval < 0 || data.Interval >= data.TTL {
		return nil, errors.New("OpenCode 设备码响应无效")
	}
	// The API returns a path relative to its own origin.
	base, _ := url.Parse(console)
	u, err := base.Parse(data.Link)
	if err != nil || u.Scheme != base.Scheme || u.Host != base.Host || u.User != nil || u.Path != "/console/device" {
		return nil, errors.New("OpenCode 授权链接无效")
	}
	link := console + "/device?" + url.Values{"user_code": {data.UserCode}, "client_id": {clientID}}.Encode()
	now := time.Now()
	interval := time.Duration(max(3, data.Interval)) * time.Second
	state := rand.Text()
	d := &device{code: data.Code, interval: interval, expires: now.Add(time.Duration(data.TTL) * time.Second), next: now.Add(interval)}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.pending) >= 32 {
		return nil, errors.New("待处理授权过多，请稍后重试")
	}
	s.pending[state] = d
	time.AfterFunc(time.Until(d.expires), func() { s.mu.Lock(); defer s.mu.Unlock(); delete(s.pending, state) })
	return api.AuthLoginStartResponse{Provider: provider, URL: link, State: state, ExpiresAt: d.expires, Metadata: object{"user_code": data.UserCode}}, nil
}

func (s *service) poll(c client, state string) (any, error) {
	failed := func(msg string) (any, error) {
		return api.AuthLoginPollResponse{Status: api.AuthLoginStatusError, Message: msg}, nil
	}
	const gone = "OpenCode 授权已失效，请重新发起"
	wait := api.AuthLoginPollResponse{Status: api.AuthLoginStatusPending}
	s.mu.Lock()
	d := s.pending[state]
	now := time.Now()
	if d == nil || !now.Before(d.expires) {
		delete(s.pending, state)
		s.mu.Unlock()
		return failed(gone)
	}
	if d.busy || now.Before(d.next) {
		s.mu.Unlock()
		return wait, nil
	}
	d.busy = true
	s.mu.Unlock()
	out, code, err := c.token(object{"grant_type": "urn:ietf:params:oauth:grant-type:device_code", "device_code": d.code})
	s.mu.Lock()
	if s.pending[state] != d {
		s.mu.Unlock()
		return failed(gone)
	}
	d.busy = false
	if out.Error == "slow_down" || code == 429 {
		d.interval += 5 * time.Second
	}
	d.next = time.Now().Add(d.interval)
	if out.Access == "" && (err != nil || out.Error == "authorization_pending" || out.Error == "slow_down" || code == 429 || code >= 500) {
		s.mu.Unlock()
		return wait, nil
	}
	delete(s.pending, state)
	s.mu.Unlock()
	if code != 200 || !printable(out.Access) || !printable(out.Refresh) || out.TTL <= 0 {
		return failed("OpenCode 授权被拒绝或已失效，请重新发起")
	}
	k := credential{Type: provider, AuthKind: "oauth", OAuthProvider: provider, Access: out.Access, Refresh: out.Refresh, Expires: out.expires()}
	if err := c.identify(&k, out.Org); err != nil {
		return failed(err.Error())
	}
	raw, _ := json.Marshal(k)
	return api.AuthLoginPollResponse{Status: api.AuthLoginStatusSuccess, Auth: k.auth(raw, "")}, nil
}

// identify records the account and picks a workspace that Go covers. The one
// approved in the browser wins; otherwise each workspace is asked in turn.
func (c client) identify(k *credential, org string) error {
	get := func(path string, out any) {
		var r api.HTTPResponse
		if c.call(abi.MethodHostHTTPDo, c.request(console+path, *k, nil), &r) == nil && r.StatusCode == 200 {
			_ = json.Unmarshal(r.Body, out)
		}
	}
	var user struct{ ID, Email string }
	get("/api/user", &user)
	k.UID, k.Email = user.ID, user.Email
	var orgs []struct{ ID, Name string }
	get("/api/orgs", &orgs)
	names := map[string]string{}
	var ids []string
	for _, o := range orgs {
		if printable(o.ID) {
			names[o.ID] = o.Name
			ids = append(ids, o.ID)
		}
	}
	if org != "" {
		if !printable(org) {
			return errors.New("OpenCode 返回的工作区无效")
		}
		ids = []string{org}
	}
	if len(ids) == 0 {
		return errors.New("未能读取 OpenCode 工作区，请重新发起")
	}
	var uncertain string
	for _, id := range ids[:min(len(ids), 20)] {
		k.Org, k.OrgName = id, names[id]
		_, err := c.readUsage(*k)
		if err == nil {
			return nil
		}
		var detail *abi.Error
		if uncertain == "" && (!errors.As(err, &detail) || (detail.HTTPStatus != http.StatusForbidden && detail.HTTPStatus != http.StatusUnauthorized)) {
			uncertain = id
		}
	}
	// A temporary failure must not discard an approved login.
	if uncertain != "" {
		k.Org, k.OrgName = uncertain, names[uncertain]
		return nil
	}
	return errors.New("所选工作区没有可用的 OpenCode Go 订阅，请确认订阅后重新授权")
}
