package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

func TestRefreshScheduleSurvivesTwoRotations(t *testing.T) {
	raw := []byte(`{"type":"opencode-go","access_token":"access","refresh_token":"start","uid":"demo","note":"keep"}`)
	previous := "start"
	for i, ttl := range []int{3600, 10} {
		next := fmt.Sprintf("rotate-%d", i)
		f := &fakeHost{route: func(req api.HTTPRequest) reply {
			var fields map[string]string
			if json.Unmarshal(req.Body, &fields) != nil || fields["refresh_token"] != previous {
				t.Fatal("stale refresh grant")
			}
			return reply{code: 200, body: fmt.Sprintf(`{"access_token":"access-%d","refresh_token":%q,"expires_in":%d}`, i, next, ttl)}
		}}
		k, err := parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		a, err := client{host: f.call}.refresh(k, raw)
		if err != nil {
			t.Fatal(err)
		}
		raw = a.StorageJSON
		k, err = parse(raw)
		if err != nil || k.Refresh != next || k.Note != "keep" {
			t.Fatal("bad stored grant")
		}
		for _, auth := range []api.AuthData{a, k.auth(raw, "")} {
			interval, err := time.ParseDuration(auth.Attributes["refresh_interval"])
			half := time.Duration(ttl) * time.Second / 2
			if err != nil || interval > half || interval < half-time.Second || auth.Metadata["refresh_token"] != next || auth.Metadata["expired"] != k.Expires {
				t.Fatalf("bad schedule on rotation %d: %v", i, interval)
			}
			exp, _ := time.Parse(time.RFC3339, k.Expires)
			if !auth.NextRefreshAfter.Before(exp) || !auth.NextRefreshAfter.After(time.Now()) {
				t.Fatal("refresh outside validity period")
			}
		}
		previous = next
	}
}

func TestStaticKeyIsNotRotated(t *testing.T) {
	k, _ := parse(keyCred())
	k.Refresh = "leftover"
	k.Expires = "2020-01-01T00:00:00Z"
	raw, _ := json.Marshal(k)
	f := &fakeHost{route: func(req api.HTTPRequest) reply {
		if !strings.HasSuffix(req.URL, "/usage") {
			t.Fatal("static key attempted OAuth")
		}
		return reply{code: 200, body: usageJSON}
	}}
	a, err := client{host: f.call}.refresh(k, raw)
	if err != nil || len(f.seen) != 1 || a.Attributes["refresh_interval"] != "" || !a.NextRefreshAfter.IsZero() || a.Metadata["expired"] != nil || a.Metadata["refresh_token"] != nil {
		t.Fatal("static key scheduled or invalid")
	}
}

func TestMissingExpiryRefreshesSoon(t *testing.T) {
	k := credential{Type: provider, Access: "a", Refresh: "r"}
	a := k.auth(nil, "")
	if a.Attributes["refresh_interval"] != "1s" || time.Until(a.NextRefreshAfter) > time.Second {
		t.Fatal("missing expiry prevented prompt refresh")
	}
}
