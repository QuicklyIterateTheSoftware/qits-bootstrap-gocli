package api

import (
	"context"
	"sync"
	"time"
)

// sent is one call a recorder was asked.
type sent struct {
	call    string // "<METHOD> <url>", FORM for PostForm
	url     string
	body    string
	headers map[string]string
}

// recorder keeps every call and answers each with answer (200 {} when nil).
type recorder struct {
	mu     sync.Mutex
	calls  []sent
	answer func(call string) Response
}

func (r *recorder) record(method, url, body string, h map[string]string) Response {
	r.mu.Lock()
	copied := map[string]string{}
	for k, v := range h {
		copied[k] = v
	}
	r.calls = append(r.calls, sent{call: method + " " + url, url: url, body: body, headers: copied})
	answer := r.answer
	r.mu.Unlock()
	if answer == nil {
		return Response{Status: 200, Body: "{}"}
	}
	return answer(method + " " + url)
}

func (r *recorder) urls() []string {
	var out []string
	for _, c := range r.calls {
		out = append(out, c.url)
	}
	return out
}

func (r *recorder) Get(_ context.Context, url string, h map[string]string) Response {
	return r.record("GET", url, "", h)
}
func (r *recorder) Head(_ context.Context, url string, h map[string]string) Response {
	return r.record("HEAD", url, "", h)
}
func (r *recorder) Delete(_ context.Context, url string, h map[string]string) Response {
	return r.record("DELETE", url, "", h)
}
func (r *recorder) PostForm(_ context.Context, url, user, password string, form map[string]string) Response {
	return r.record("FORM", url, EncodeForm(form), map[string]string{"Authorization": Basic(user, password)})
}
func (r *recorder) PostJSON(_ context.Context, url, json string, h map[string]string) Response {
	return r.record("POST", url, json, h)
}
func (r *recorder) PatchJSON(_ context.Context, url, json string, h map[string]string) Response {
	return r.record("PATCH", url, json, h)
}
func (r *recorder) PutJSON(_ context.Context, url, json string, h map[string]string) Response {
	return r.record("PUT", url, json, h)
}
func (r *recorder) PutFile(_ context.Context, url, file string, _ time.Duration, h map[string]string) Response {
	return r.record("PUT", url, file, h)
}

// answering answers every call with one response.
func answering(status int, body string) *recorder {
	return &recorder{answer: func(string) Response { return Response{Status: status, Body: body} }}
}
