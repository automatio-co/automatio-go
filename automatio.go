// Package automatio is a client for the Automatio API: give an AI agent a task,
// search the web, read a page and take a screenshot.
//
// Create an API key at https://automatio.ai/integrations?tab=api-keys.
package automatio

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	defaultBaseURL = "https://automatio.ai/api/v1"
	keysURL        = "https://automatio.ai/integrations?tab=api-keys"
	maxTries       = 3
	// DefaultPollInterval is the time between two looks at a task.
	DefaultPollInterval = 4 * time.Second
)

// Client calls the API. It is safe for concurrent use.
type Client struct {
	key     string
	baseURL string
	http    *http.Client
	// pause is the wait before the first repeat; it grows with each try.
	pause time.Duration
}

// Option changes a Client.
type Option func(*Client)

// WithHTTPClient sends the requests through c, for example with a proxy.
// Redirects are never followed, whatever c says, so the key goes to Automatio only.
func WithHTTPClient(c *http.Client) Option {
	return func(client *Client) {
		if c != nil {
			client.http = c
		}
	}
}

// New returns a client. An empty key means the environment variable AUTOMATIO_API_KEY.
func New(apiKey string, options ...Option) *Client {
	if apiKey == "" {
		apiKey = os.Getenv("AUTOMATIO_API_KEY")
	}
	client := &Client{
		key:     strings.TrimSpace(apiKey),
		baseURL: defaultBaseURL,
		http:    &http.Client{Timeout: 90 * time.Second},
		pause:   time.Second,
	}
	for _, option := range options {
		option(client)
	}
	own := *client.http
	own.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	client.http = &own
	return client
}

// Error is a call that Automatio refused. The message says what to do about it.
type Error struct {
	StatusCode int
	Message    string
}

func (e *Error) Error() string { return fmt.Sprintf("automatio (%d): %s", e.StatusCode, e.Message) }

// Status is the state of a task.
type Status string

const (
	StatusRunning       Status = "running"
	StatusAwaitingInput Status = "awaiting_input"
	StatusCompleted     Status = "completed"
	StatusFailed        Status = "failed"
	StatusCancelled     Status = "cancelled"
)

// Task is a task and, once it has ended, its result.
type Task struct {
	ID           string  `json:"id"`
	Status       Status  `json:"status"`
	Result       string  `json:"result"`
	CreditsSpent float64 `json:"creditsSpent"`
}

// TaskInput describes a new task.
type TaskInput struct {
	// Goal is what the agent should do, in plain words.
	Goal string `json:"goal"`
	// ConversationID is the id of an earlier task, to continue its conversation.
	ConversationID string `json:"conversationId,omitempty"`
	// Model is a model id from https://automatio.ai/api/v1/catalog. Empty means the default of the key's owner.
	Model string `json:"model,omitempty"`
	// IdempotencyKey is your own name for this task. The same value again returns
	// the same task. Empty means a new value for each call.
	IdempotencyKey string `json:"idempotencyKey"`
}

// StartTask starts a task and returns its id at once. Read it with GetTask or WaitForTask.
func (c *Client) StartTask(ctx context.Context, input TaskInput) (string, error) {
	if input.IdempotencyKey == "" {
		id := make([]byte, 16)
		if _, err := rand.Read(id); err != nil {
			return "", err
		}
		input.IdempotencyKey = fmt.Sprintf("go-%x", id)
	}
	var started struct {
		JobID string `json:"jobId"`
	}
	if err := c.do(ctx, http.MethodPost, "/agent", input, true, &started); err != nil {
		return "", err
	}
	if started.JobID == "" {
		return "", errors.New("automatio: an answer without a task id")
	}
	return started.JobID, nil
}

// GetTask returns the status of a task and, once it has ended, its result.
func (c *Client) GetTask(ctx context.Context, id string) (*Task, error) {
	task := &Task{}
	if err := c.do(ctx, http.MethodGet, "/agent/"+url.PathEscape(id), nil, true, task); err != nil {
		return nil, err
	}
	task.ID = id
	return task, nil
}

// WaitForTask looks at a task until it stops running. The context ends the wait;
// the task itself keeps running, and the last state seen is returned with the
// context's error. A poll of zero means DefaultPollInterval.
func (c *Client) WaitForTask(ctx context.Context, id string, poll time.Duration) (*Task, error) {
	if poll <= 0 {
		poll = DefaultPollInterval
	}
	last := &Task{ID: id, Status: StatusRunning}
	for {
		task, err := c.GetTask(ctx, id)
		if err != nil {
			if ctx.Err() != nil {
				return last, ctx.Err()
			}
			return nil, err
		}
		if task.Status != StatusRunning {
			return task, nil
		}
		last = task
		if err := sleep(ctx, poll); err != nil {
			return last, err
		}
	}
}

// RunTask starts a task and waits for it. Give the context a deadline: a task can take many minutes.
func (c *Client) RunTask(ctx context.Context, input TaskInput) (*Task, error) {
	id, err := c.StartTask(ctx, input)
	if err != nil {
		return nil, err
	}
	return c.WaitForTask(ctx, id, 0)
}

// SearchInput describes a web search.
type SearchInput struct {
	Query string `json:"query"`
	// Country is a two-letter country code for local results, for example "de".
	Country string `json:"country,omitempty"`
	// Language is a two-letter language code of the results, for example "en".
	Language string `json:"language,omitempty"`
}

// SearchResult is one page found by Search.
type SearchResult struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
	Date        string `json:"date"`
}

// Search searches the web.
func (c *Client) Search(ctx context.Context, input SearchInput) ([]SearchResult, error) {
	var data struct {
		Results []SearchResult `json:"results"`
	}
	err := c.tool(ctx, "web_search", input, &data)
	return data.Results, err
}

// Page is a web page as Markdown.
type Page struct {
	URL     string `json:"url"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

// ReadPage reads one page.
func (c *Client) ReadPage(ctx context.Context, pageURL string) (*Page, error) {
	page := &Page{}
	if err := c.tool(ctx, "web_read_url", map[string]string{"url": pageURL}, page); err != nil {
		return nil, err
	}
	return page, nil
}

// ScreenshotInput describes a screenshot.
type ScreenshotInput struct {
	URL string `json:"url"`
	// Device is "desktop", "tablet" or "mobile". Empty means desktop.
	Device string `json:"device,omitempty"`
	// FullPage takes the whole page and not only the first screen.
	FullPage bool `json:"fullPage,omitempty"`
}

// Screenshot is a picture of a page.
type Screenshot struct {
	ScreenshotURL string `json:"screenshotUrl"`
	Title         string `json:"title"`
	// ExpiresAt is when the link stops working.
	ExpiresAt time.Time `json:"expiresAt"`
}

// Screenshot takes a picture of a page and returns a link to it.
func (c *Client) Screenshot(ctx context.Context, input ScreenshotInput) (*Screenshot, error) {
	shot := &Screenshot{}
	if err := c.tool(ctx, "web_screenshot", input, shot); err != nil {
		return nil, err
	}
	return shot, nil
}

// CheckKey asks whether the key works. It is free.
func (c *Client) CheckKey(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/me", nil, true, nil)
}

func (c *Client) tool(ctx context.Context, name string, input, data any) error {
	var answer struct {
		Success *bool           `json:"success"`
		Data    json.RawMessage `json:"data"`
		Error   string          `json:"error"`
	}
	if err := c.do(ctx, http.MethodPost, "/tools/"+name, input, false, &answer); err != nil {
		return err
	}
	if (answer.Success != nil && !*answer.Success) || len(answer.Data) == 0 || string(answer.Data) == "null" {
		if answer.Error == "" {
			answer.Error = "an answer without data"
		}
		return fmt.Errorf("automatio: %s", answer.Error)
	}
	return json.Unmarshal(answer.Data, data)
}

// do sends one request. repeatable is false for a call that costs credits each
// time: it is repeated only when it was refused before it ran (429).
func (c *Client) do(ctx context.Context, method, path string, input any, repeatable bool, output any) error {
	if c.key == "" {
		return errors.New("automatio: set AUTOMATIO_API_KEY or pass a key to New. Create a key at " + keysURL)
	}
	var body []byte
	if input != nil {
		var err error
		if body, err = json.Marshal(input); err != nil {
			return err
		}
	}
	for attempt := 1; ; attempt++ {
		pause := time.Duration(attempt) * c.pause
		response, err := c.send(ctx, method, path, body)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if attempt >= maxTries || !repeatable {
				return fmt.Errorf("automatio: %w", err)
			}
		} else {
			content, readErr := io.ReadAll(response.Body)
			response.Body.Close()
			if response.StatusCode < 300 {
				if readErr != nil {
					return fmt.Errorf("automatio: %w", readErr)
				}
				if output == nil {
					return nil
				}
				return json.Unmarshal(content, output)
			}
			again := response.StatusCode == http.StatusTooManyRequests || (repeatable && response.StatusCode >= 500)
			if !again || attempt >= maxTries {
				return refusal(response.StatusCode, content)
			}
			if seconds, err := strconv.Atoi(response.Header.Get("Retry-After")); err == nil && seconds > 0 {
				pause = min(time.Duration(seconds)*time.Second, time.Minute)
			}
		}
		if err := sleep(ctx, pause); err != nil {
			return err
		}
	}
}

func (c *Client) send(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+c.key)
	request.Header.Set("Accept", "application/json")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return c.http.Do(request)
}

func refusal(status int, content []byte) *Error {
	var body struct {
		Error  any `json:"error"`
		Remedy struct {
			Action string `json:"action"`
			URL    string `json:"url"`
		} `json:"remedy"`
	}
	_ = json.Unmarshal(content, &body)
	said, ok := body.Error.(string)
	if !ok || said == "" {
		said = "The call was refused."
	}
	for _, part := range []string{body.Remedy.Action, body.Remedy.URL} {
		if part != "" {
			said += " " + part
		}
	}
	return &Error{StatusCode: status, Message: said}
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
