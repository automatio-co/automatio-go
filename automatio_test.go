package automatio

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

type call struct {
	method, path, auth string
	body               map[string]any
}

type answer struct {
	status int
	body   string
	header map[string]string
}

// fake returns a client whose calls get these answers, the last one again and again.
func fake(t *testing.T, answers ...answer) (*Client, *[]call) {
	t.Helper()
	calls := &[]call{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen := call{method: r.Method, path: r.URL.EscapedPath(), auth: r.Header.Get("Authorization")}
		_ = json.NewDecoder(r.Body).Decode(&seen.body)
		*calls = append(*calls, seen)
		next := answers[min(len(*calls), len(answers))-1]
		for name, value := range next.header {
			w.Header().Set(name, value)
		}
		w.WriteHeader(next.status)
		_, _ = w.Write([]byte(next.body))
	}))
	t.Cleanup(server.Close)
	client := New("aut_test_FAKE_key")
	client.baseURL = server.URL
	client.pause = time.Millisecond
	return client, calls
}

func TestTaskIsStartedOnceAndRead(t *testing.T) {
	client, calls := fake(t, answer{status: 202, body: `{"jobId":"job/1"}`}, answer{status: 200, body: `{"status":"running"}`}, answer{status: 200, body: `{"status":"completed","result":"Three.","creditsSpent":9}`})
	id, err := client.StartTask(context.Background(), TaskInput{Goal: "How many?"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := client.WaitForTask(context.Background(), id, time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Task{ID: "job/1", Status: StatusCompleted, Result: "Three.", CreditsSpent: 9}); *task != want {
		t.Fatalf("got %+v", task)
	}
	first := (*calls)[0]
	if first.method != "POST" || first.path != "/agent" || first.auth != "Bearer aut_test_FAKE_key" || first.body["goal"] != "How many?" {
		t.Fatalf("got %+v", first)
	}
	if (*calls)[1].path != "/agent/job%2F1" || len(*calls) != 3 {
		t.Fatalf("got %+v", *calls)
	}
}

func TestRepeatedStartKeepsItsKey(t *testing.T) {
	client, calls := fake(t, answer{status: 503, body: `{}`}, answer{status: 202, body: `{"jobId":"a"}`})
	for range 2 {
		if _, err := client.StartTask(context.Background(), TaskInput{Goal: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	key := func(i int) any { return (*calls)[i].body["idempotencyKey"] }
	if key(0) != key(1) || key(0) == key(2) || key(0) == "" {
		t.Fatalf("got %v %v %v", key(0), key(1), key(2))
	}
}

func TestContextEndsTheWaitAndReturnsTheLastState(t *testing.T) {
	client, _ := fake(t, answer{status: 200, body: `{"status":"running","creditsSpent":2}`})
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	task, err := client.WaitForTask(ctx, "slow", time.Hour)
	if !errors.Is(err, context.DeadlineExceeded) || task.CreditsSpent != 2 || task.Status != StatusRunning {
		t.Fatalf("got %+v, %v", task, err)
	}
}

func TestRefusalSaysWhatFixesIt(t *testing.T) {
	client, calls := fake(t, answer{status: 402, body: `{"error":"Out of credits.","remedy":{"action":"Add credits.","url":"https://automatio.ai/pricing"}}`})
	_, err := client.Search(context.Background(), SearchInput{Query: "x"})
	var refused *Error
	if !errors.As(err, &refused) || refused.StatusCode != 402 || refused.Message != "Out of credits. Add credits. https://automatio.ai/pricing" {
		t.Fatalf("got %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("%d calls", len(*calls))
	}
}

func TestPaidCallIsNotRepeatedAfterAServerError(t *testing.T) {
	client, calls := fake(t, answer{status: 502, body: `<html>`})
	if _, err := client.ReadPage(context.Background(), "https://example.com"); err == nil || !strings.Contains(err.Error(), "502") {
		t.Fatalf("got %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("%d calls", len(*calls))
	}
}

func TestTooManyRequestsIsRepeated(t *testing.T) {
	client, calls := fake(t, answer{status: 429, body: `{}`}, answer{status: 200, body: `{"success":true,"data":{"results":[{"title":"a","url":"u"}]}}`})
	found, err := client.Search(context.Background(), SearchInput{Query: "x", Country: "de"})
	if err != nil || len(found) != 1 || found[0].URL != "u" || len(*calls) != 2 {
		t.Fatalf("got %+v, %v", found, err)
	}
	if _, sent := (*calls)[1].body["language"]; sent || (*calls)[1].body["country"] != "de" {
		t.Fatalf("got %+v", (*calls)[1].body)
	}
}

func TestToolThatFailedIsAnError(t *testing.T) {
	client, _ := fake(t, answer{status: 200, body: `{"success":false,"error":"The page did not open."}`})
	if _, err := client.Screenshot(context.Background(), ScreenshotInput{URL: "https://example.com"}); err == nil || !strings.Contains(err.Error(), "did not open") {
		t.Fatalf("got %v", err)
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	client, calls := fake(t, answer{status: 302, body: `{}`, header: map[string]string{"Location": "/elsewhere"}})
	if err := client.CheckKey(context.Background()); err == nil || len(*calls) != 1 {
		t.Fatalf("got %v after %d calls", err, len(*calls))
	}
}

func TestWithoutAKeyNothingIsSent(t *testing.T) {
	t.Setenv("AUTOMATIO_API_KEY", "")
	if err := New("").CheckKey(context.Background()); err == nil || !strings.Contains(err.Error(), "Create a key at") {
		t.Fatalf("got %v", err)
	}
}

// AUTOMATIO_LIVE_DATA_KEY and AUTOMATIO_LIVE_TASK_KEY switch on calls to the live API.
func TestLive(t *testing.T) {
	data, task := os.Getenv("AUTOMATIO_LIVE_DATA_KEY"), os.Getenv("AUTOMATIO_LIVE_TASK_KEY")
	if data == "" || task == "" {
		t.Skip("no live keys")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	client := New(data)
	if err := client.CheckKey(ctx); err != nil {
		t.Fatal(err)
	}
	found, err := client.Search(ctx, SearchInput{Query: "heat pumps", Country: "de"})
	if err != nil || len(found) == 0 {
		t.Fatalf("%v %v", found, err)
	}
	page, err := client.ReadPage(ctx, "https://example.com")
	if err != nil || page.Title != "Example Domain" {
		t.Fatalf("%+v %v", page, err)
	}
	shot, err := client.Screenshot(ctx, ScreenshotInput{URL: "https://example.com", Device: "mobile"})
	if err != nil || shot.ExpiresAt.IsZero() {
		t.Fatalf("%+v %v", shot, err)
	}
	done, err := New(task).RunTask(ctx, TaskInput{Goal: "Reply with the word ok. Use no tools."})
	if err != nil || done.Status != StatusCompleted {
		t.Fatalf("%+v %v", done, err)
	}
	t.Logf("%q for %v credits", done.Result, done.CreditsSpent)
}
