// Package apitest is an api.Requester that answers by method and url and keeps every call it was
// asked (Java: the phases' CannedHttp).
//
// What a test asserts with it is what went over the wire, because that is what a live boot would
// have done. A call nothing answers is a 500 naming itself, so a test that forgot one fails on the
// call rather than on whatever the code made of an empty answer.
package apitest

import (
	"context"
	"sync"
	"time"

	"qits.wohlben.eu/qits-bootstrap-gocli/internal/api"
)

// Canned answers "<METHOD> <url>" — GET, HEAD, DELETE, POST (PostJSON and the body-less Post),
// PATCH, PUT (PutJSON and PutFile) and FORM (PostForm, whose body is the user it presents).
type Canned struct {
	mu      sync.Mutex
	Calls   []string
	Bodies  map[string]string
	Headers map[string]map[string]string
	answers map[string]func() api.Response
}

var _ api.Requester = (*Canned)(nil)

// New is a Canned that answers nothing yet.
func New() *Canned {
	return &Canned{Bodies: map[string]string{}, Headers: map[string]map[string]string{},
		answers: map[string]func() api.Response{}}
}

// Answer answers call with status and body.
func (c *Canned) Answer(call string, status int, body string) *Canned {
	return c.AnswerWith(call, func() api.Response { return api.Response{Status: status, Body: body} })
}

// AnswerWith is an answer that is decided when it is asked for — a listing that changes between
// two reads.
func (c *Canned) AnswerWith(call string, answer func() api.Response) *Canned {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answers[call] = answer
	return c
}

func (c *Canned) answer(call, body string, sent map[string]string) api.Response {
	c.mu.Lock()
	c.Calls = append(c.Calls, call)
	c.Bodies[call] = body
	copied := map[string]string{}
	for k, v := range sent {
		copied[k] = v
	}
	c.Headers[call] = copied
	answer := c.answers[call]
	c.mu.Unlock()
	if answer == nil {
		return api.Response{Status: 500, Body: "unexpected " + call}
	}
	return answer()
}

func (c *Canned) Get(_ context.Context, url string, h map[string]string) api.Response {
	return c.answer("GET "+url, "", h)
}

func (c *Canned) Head(_ context.Context, url string, h map[string]string) api.Response {
	return c.answer("HEAD "+url, "", h)
}

func (c *Canned) Delete(_ context.Context, url string, h map[string]string) api.Response {
	return c.answer("DELETE "+url, "", h)
}

// PostForm keeps the client that asked, as the body; the form is not kept.
func (c *Canned) PostForm(_ context.Context, url, user, _ string, _ map[string]string) api.Response {
	return c.answer("FORM "+url, user, map[string]string{})
}

func (c *Canned) PostJSON(_ context.Context, url, json string, h map[string]string) api.Response {
	return c.answer("POST "+url, json, h)
}

func (c *Canned) PatchJSON(_ context.Context, url, json string, h map[string]string) api.Response {
	return c.answer("PATCH "+url, json, h)
}

func (c *Canned) PutJSON(_ context.Context, url, json string, h map[string]string) api.Response {
	return c.answer("PUT "+url, json, h)
}

// PutFile keeps the file's path as the body.
func (c *Canned) PutFile(_ context.Context, url, file string, _ time.Duration, h map[string]string) api.Response {
	return c.answer("PUT "+url, file, h)
}

// Sent is every call so far, in order.
func (c *Canned) Sent() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.Calls...)
}
