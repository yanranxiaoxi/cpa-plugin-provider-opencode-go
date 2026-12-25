package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	abi "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginabi"
	api "github.com/router-for-me/CLIProxyAPI/v8/sdk/pluginapi"
)

type reply struct {
	code   int
	body   string
	header http.Header
}

// fakeHost answers HTTP callbacks from a route function and records streams.
type fakeHost struct {
	mu     sync.Mutex
	route  func(api.HTTPRequest) reply
	seen   []api.HTTPRequest
	chunks []string
	out    []string
	closed chan string
}

func (f *fakeHost) call(method string, raw []byte) ([]byte, error) {
	var in struct {
		api.HTTPRequest
		Payload []byte `json:"payload"`
		Error   string `json:"error"`
	}
	_ = json.Unmarshal(raw, &in)
	f.mu.Lock()
	defer f.mu.Unlock()
	ok := func(v any) ([]byte, error) { return json.Marshal(object{"ok": true, "result": v}) }
	switch method {
	case abi.MethodHostHTTPDo:
		f.seen = append(f.seen, in.HTTPRequest)
		r := f.route(in.HTTPRequest)
		return ok(api.HTTPResponse{StatusCode: r.code, Headers: r.header, Body: []byte(r.body)})
	case abi.MethodHostHTTPDoStream:
		f.seen = append(f.seen, in.HTTPRequest)
		r := f.route(in.HTTPRequest)
		if r.code != 200 {
			f.chunks = []string{r.body}
		}
		return ok(object{"status_code": r.code, "stream_id": "http", "headers": r.header})
	case abi.MethodHostHTTPStreamRead:
		if len(f.chunks) == 0 {
			return ok(object{"done": true})
		}
		b := []byte(f.chunks[0])
		f.chunks = f.chunks[1:]
		return ok(object{"payload": b, "done": len(f.chunks) == 0})
	case abi.MethodHostStreamEmit:
		f.out = append(f.out, string(in.Payload))
	case abi.MethodHostStreamClose:
		f.closed <- in.Error
	}
	return ok(object{})
}

const modelsJSON = `{"data":[
{"id":"alpha","name":"Alpha","type":"chat","modalities":{"input":["text","image/png","image/jpeg","application/pdf"],"output":["text"]},"capabilities":{"tools":{"supported":true},"reasoning":{"supported":true,"toggle":true,"effort":["none","low","max"]}},"limit":{"context":1000,"output":100},"go":{"training":true}},
{"id":"budget","type":"chat","modalities":{"input":["text"],"output":["text"]},"capabilities":{"reasoning":{"supported":true,"toggle":true,"budget":{"max":4096}}}},
{"id":"plain","type":"chat","modalities":{"input":["text"],"output":["text"]}},
{"id":"alpha","type":"chat","modalities":{"output":["text"]}},
{"id":"promo-free","type":"chat","modalities":{"output":["text"]}},
{"id":"old","type":"chat","status":"deprecated","modalities":{"output":["text"]}},
{"id":"decide","type":"decision","modalities":{"output":["decision"]}},
{"id":"embed","type":"embedding","modalities":{"output":["embedding"]}}]}`

const usageJSON = `{"usage":{"rolling":{"status":"ok","percent":30,"resetsAt":"2999-01-01T05:00:00.000Z"},"weekly":{"status":"rate-limited","percent":100,"resetsAt":"2999-01-03T00:00:00.000Z"},"monthly":{"status":"ok","percent":50,"resetsAt":"2999-02-01T00:00:00.000Z"}}}`

func keyCred() []byte { return []byte(`{"type":"opencode-go","api_key":"fixture-key","note":"n"}`) }

func TestModels(t *testing.T) {
	f := &fakeHost{route: func(r api.HTTPRequest) reply { return reply{code: 200, body: modelsJSON} }}
	k, _ := parse(keyCred())
	out, err := client{host: f.call}.models(k)
	if err != nil || len(out.Models) != 3 {
		t.Fatalf("%v %+v", err, out.Models)
	}
	a, b, p := out.Models[0], out.Models[1], out.Models[2]
	if a.ID != "alpha" || strings.Join(a.SupportedInputModalities, ",") != "text,image,pdf" || a.ContextLength != 1000 ||
		strings.Join(a.Thinking.Levels, ",") != "low,max" || !a.Thinking.ZeroAllowed || !strings.Contains(a.Description, "训练") {
		t.Fatalf("%+v %+v", a, a.Thinking)
	}
	if b.Thinking.Max != 4096 || !b.Thinking.ZeroAllowed || p.Thinking != nil {
		t.Fatalf("%+v %+v", b.Thinking, p.Thinking)
	}
	if h := f.seen[0].Headers; h.Get("Authorization") != "Bearer fixture-key" || !strings.HasPrefix(h.Get("User-Agent"), "cpa-opencode-go/") || h.Get("X-Opencode-Org-Id") != "" {
		t.Fatal("wrong identity headers")
	}
}

func TestQuota(t *testing.T) {
	f := &fakeHost{route: func(r api.HTTPRequest) reply { return reply{code: 200, body: usageJSON} }}
	k, _ := parse(keyCred())
	out, err := client{host: f.call}.quota(k)
	if err != nil || len(out.Groups) != 1 || len(out.Groups[0].Buckets) != 3 {
		t.Fatalf("%v %+v", err, out)
	}
	b := out.Groups[0].Buckets
	if b[0].Window != "5h" || b[0].RemainingFraction != 0.7 || b[0].ResetTime != "2999-01-01T05:00:00Z" || b[1].RemainingFraction != 0 || b[2].RemainingFraction != 0.5 {
		t.Fatalf("%+v", b)
	}
	f.route = func(api.HTTPRequest) reply {
		return reply{code: 403, body: `{"type":"error","error":{"type":"EntitlementError","message":"OpenCode Go subscription required."}}`}
	}
	if _, err = (client{host: f.call}).quota(k); err == nil || !strings.Contains(err.Error(), "subscription required") {
		t.Fatal("entitlement message lost", err)
	}
}

func TestExecuteProtocols(t *testing.T) {
	for _, tc := range []struct{ format, path string }{
		{"openai", "/openai/v1/chat/completions"}, {"openai-response", "/openai/v1/responses"}, {"claude", "/anthropic/v1/messages"},
	} {
		f := &fakeHost{route: func(r api.HTTPRequest) reply {
			if strings.HasSuffix(r.URL, "/models") {
				return reply{code: 200, body: modelsJSON}
			}
			return reply{code: 200, body: `{"ok":true}`}
		}}
		s := newService(f.call)
		req := api.ExecutorRequest{AuthID: "a", StorageJSON: keyCred(), Model: "alpha", Format: tc.format, Payload: []byte(`{"model":"x"}`),
			Headers: http.Header{"Anthropic-Beta": {"beta-1"}}, Metadata: object{"canonical_session_id": "conversation"}}
		if _, err := s.execute(client{host: f.call}, req, "", false); err != nil {
			t.Fatal(err)
		}
		got := f.seen[1]
		if got.URL != gateway+tc.path || !strings.Contains(string(got.Body), `"model":"alpha"`) || !strings.Contains(string(got.Body), `"stream":false`) {
			t.Fatal(tc.format, got.URL, string(got.Body))
		}
		if (got.Headers.Get("Anthropic-Beta") == "beta-1") != (tc.format == "claude") || (got.Headers.Get("Anthropic-Version") != "") != (tc.format == "claude") {
			t.Fatal("anthropic headers")
		}
		if id := got.Headers.Get("X-Opencode-Session"); id != session(req) || !strings.HasPrefix(id, "ses_") || strings.Contains(id, "conversation") {
			t.Fatal("session", id)
		}
		req.Model = "promo-free"
		if _, err := s.execute(client{host: f.call}, req, "", false); err == nil {
			t.Fatal("model outside the catalog accepted")
		}
	}
}

func TestSessionPerConversation(t *testing.T) {
	a := api.ExecutorRequest{AuthID: "a", Metadata: object{"derived_session_id": "one"}}
	b := api.ExecutorRequest{AuthID: "a", Metadata: object{"derived_session_id": "two"}}
	if session(a) != session(a) || session(a) == session(b) {
		t.Fatal("session is not stable per conversation")
	}
	if session(api.ExecutorRequest{}) == session(api.ExecutorRequest{}) {
		t.Fatal("unrelated requests share a session")
	}
}

func TestStream(t *testing.T) {
	for _, tc := range []struct {
		format string
		chunks []string
		want   string
		failed bool
	}{
		{"openai", []string{": ping\n\nda", "ta: {\"a\":1}\n\ndata: [DO", "NE]\n\n"}, "data: {\"a\":1}\n\n|data: [DONE]\n\n", false},
		{"openai-response", []string{"event: x\ndata: {\"type\":\"response.completed\"}\n\n"}, "data: {\"type\":\"response.completed\"}\n\n", false},
		{"claude", []string{"event: message_stop\r\ndata: {\"type\":\"message_stop\"}\r\n\r\n"}, "event: message_stop\n|data: {\"type\":\"message_stop\"}\n\n", false},
		{"openai", []string{"data: {\"type\":\"message_stop\"}\n\n"}, "data: {\"type\":\"message_stop\"}\n\n", true},
	} {
		f := &fakeHost{chunks: tc.chunks, closed: make(chan string, 1)}
		client{host: f.call}.pipe("http", "out", tc.format)
		if got := strings.Join(f.out, "|"); got != tc.want || (<-f.closed != "") != tc.failed {
			t.Fatalf("%s: %q", tc.format, got)
		}
	}
}

func TestRateLimit(t *testing.T) {
	usage := usageJSON
	f := &fakeHost{closed: make(chan string, 1)}
	f.route = func(r api.HTTPRequest) reply {
		switch {
		case strings.HasSuffix(r.URL, "/models"):
			return reply{code: 200, body: modelsJSON}
		case strings.HasSuffix(r.URL, "/usage"):
			return reply{code: 200, body: usage}
		}
		return reply{code: 429, body: `{"error":{"message":"slow down"}}`, header: http.Header{"Retry-After": {"7"}}}
	}
	req := api.ExecutorRequest{StorageJSON: keyCred(), Model: "alpha", Payload: []byte(`{}`)}
	for _, stream := range []bool{false, true} {
		_, err := newService(f.call).execute(client{host: f.call}, req, "out", stream)
		if e, ok := err.(*abi.Error); !ok || e.Code != "credential_quota" || e.RetryAfterSeconds < 1000 {
			t.Fatalf("%v %+v", stream, err)
		}
	}
	usage = strings.ReplaceAll(usageJSON, "rate-limited", "ok")
	_, err := newService(f.call).execute(client{host: f.call}, req, "out", false)
	if e, ok := err.(*abi.Error); !ok || e.Code != "opencode_go_http" || e.RetryAfterSeconds != 7 || !strings.Contains(e.Message, "slow down") {
		t.Fatalf("provider limit treated as quota: %+v", err)
	}
}

func TestKeyLogin(t *testing.T) {
	code := 403
	f := &fakeHost{route: func(r api.HTTPRequest) reply { return reply{code: code, body: usageJSON} }}
	s := newService(f.call)
	defer s.Close()
	c := client{host: f.call}
	l, err := s.startKey()
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(object{"state": l.State, "key": "fixture-key"})
	r := api.ManagementRequest{Method: "POST", Path: "/" + provider + "/connect", Body: body}
	if s.manage(c, r).StatusCode != 422 {
		t.Fatal("key without a subscription accepted")
	}
	code = 200
	if res := s.manage(c, r); res.StatusCode != 200 || strings.Contains(string(res.Body), "fixture-key") {
		t.Fatal(string(res.Body))
	}
	if s.manage(c, r).StatusCode != 409 {
		t.Fatal("replayed")
	}
	if p := s.pollKey(l.State); p.Status != api.AuthLoginStatusSuccess || p.Auth.Metadata["access_token"] != nil {
		t.Fatal("poll")
	}
}
