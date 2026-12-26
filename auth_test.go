package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestDeviceLogin(t *testing.T) {
	step := 0
	f := &fakeHost{}
	f.route = func(r api.HTTPRequest) reply {
		switch strings.TrimPrefix(r.URL, "https://opencode.ai") {
		case "/console/auth/device/code":
			return reply{code: 200, body: `{"device_code":"private","user_code":"AB-CD","verification_uri":"/console/device","expires_in":600,"interval":5}`}
		case "/console/auth/device/token":
			step++
			switch step {
			case 1:
				return reply{code: 400, body: `{"error":"authorization_pending"}`}
			case 2:
				return reply{code: 400, body: `{"error":"slow_down"}`}
			}
			return reply{code: 200, body: `{"access_token":"access-1","refresh_token":"refresh-1","expires_in":3600}`}
		case "/console/api/user":
			return reply{code: 200, body: `{"id":"user-1","email":"mock@example.org"}`}
		case "/console/api/orgs":
			return reply{code: 200, body: `[{"id":"org-free","name":"Free"},{"id":"org-go","name":"Paid"}]`}
		case "/inference/go/v1/usage":
			if r.Headers.Get("X-Opencode-Org-Id") == "org-go" {
				return reply{code: 200, body: usageJSON}
			}
			return reply{code: 403}
		}
		t.Error("unexpected", r.URL)
		return reply{code: 500}
	}
	s := newService(f.call)
	defer s.Close()
	c := client{host: f.call}
	v, err := s.start(c)
	if err != nil {
		t.Fatal(err)
	}
	l := v.(api.AuthLoginStartResponse)
	if b, _ := json.Marshal(l); strings.Contains(string(b), "private") || l.URL != "https://opencode.ai/console/device?client_id=opencode-cli&user_code=AB-CD" {
		t.Fatal("bad link", l.URL)
	}
	var p api.AuthLoginPollResponse
	for i, want := range []api.AuthLoginStatus{api.AuthLoginStatusPending, api.AuthLoginStatusPending, api.AuthLoginStatusPending, api.AuthLoginStatusSuccess} {
		if i > 0 {
			s.mu.Lock()
			s.pending[l.State].next = time.Time{}
			s.mu.Unlock()
		}
		v, _ := s.poll(c, l.State)
		if p = v.(api.AuthLoginPollResponse); p.Status != want {
			t.Fatal(i, p.Status, p.Message)
		}
	}
	k, err := parse(p.Auth.StorageJSON)
	if p.Auth.Attributes["refresh_interval"] == "" {
		t.Fatal("device login has no background refresh interval")
	}
	if err != nil || k.Org != "org-go" || k.OrgName != "Paid" || k.Email != "mock@example.org" || p.Auth.Metadata["refresh_token"] != "refresh-1" {
		t.Fatalf("%v %+v", err, k)
	}
	if v, _ := s.poll(c, l.State); v.(api.AuthLoginPollResponse).Status != api.AuthLoginStatusError {
		t.Fatal("replayed")
	}
}

func TestDeviceLoginNeedsSubscription(t *testing.T) {
	code := 403
	f := &fakeHost{route: func(r api.HTTPRequest) reply {
		if strings.HasSuffix(r.URL, "/usage") {
			return reply{code: code}
		}
		return reply{code: 500}
	}}
	c := client{host: f.call}
	k := credential{Type: provider, Access: "a"}
	if c.identify(&k, "org-1") == nil {
		t.Fatal("workspace without Go accepted")
	}
	code = 503
	if err := c.identify(&k, "org-1"); err != nil || k.Org != "org-1" {
		t.Fatal("temporary failure discarded the login", err)
	}
	if c.identify(&k, "") == nil {
		t.Fatal("missing workspace accepted")
	}
}

func TestDeviceLinkMustBeOfficial(t *testing.T) {
	for _, link := range []string{"https://evil.test/console/device", "http://opencode.ai/console/device", "//evil.test/console/device", "/other"} {
		f := &fakeHost{route: func(api.HTTPRequest) reply {
			return reply{code: 200, body: `{"device_code":"a","user_code":"b","expires_in":300,"verification_uri":"` + link + `"}`}
		}}
		if _, err := newService(f.call).start(client{host: f.call}); err == nil {
			t.Fatal("accepted", link)
		}
	}
}

func TestRefreshKeepsUnknownFields(t *testing.T) {
	r := reply{code: 200, body: `{"access_token":"access-2","refresh_token":"refresh-2","expires_in":3600}`}
	f := &fakeHost{route: func(q api.HTTPRequest) reply {
		if !strings.Contains(string(q.Body), `"refresh_token":"refresh-1"`) || q.Headers.Get("Authorization") != "" {
			t.Error("bad refresh request")
		}
		return r
	}}
	raw := []byte(`{"type":"opencode-go","access_token":"access-1","refresh_token":"refresh-1","expired":"2020-01-01T00:00:00Z","uid":"u","org_id":"o","note":"keep","priority":10}`)
	k, err := parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	auth, err := client{host: f.call}.refresh(k, raw)
	if err != nil || auth.ID != k.auth(raw, "").ID || auth.Metadata["note"] != "keep" || auth.Metadata["access_token"] != "access-2" || !strings.Contains(string(auth.StorageJSON), `"priority":10`) || time.Until(auth.NextRefreshAfter) < 50*time.Minute {
		t.Fatalf("%v %s", err, auth.StorageJSON)
	}
	r = reply{code: 401, body: `{"error":"invalid_grant"}`}
	if _, err = (client{host: f.call}).refresh(k, raw); err == nil {
		t.Fatal("revoked login refreshed")
	}
}
