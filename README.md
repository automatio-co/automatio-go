# Automatio for Go

[![Go Reference](https://pkg.go.dev/badge/github.com/automatio-co/automatio-go.svg)](https://pkg.go.dev/github.com/automatio-co/automatio-go)

A small client for the [Automatio](https://automatio.ai) API: give an AI agent a task, search the web, read a page, take a screenshot. No dependencies.

```bash
go get github.com/automatio-co/automatio-go
```

Create an API key at [automatio.ai/integrations](https://automatio.ai/integrations?tab=api-keys) and set it as `AUTOMATIO_API_KEY`, or pass it to `New`. For tasks, switch on agent runs for the key.

```go
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/automatio-co/automatio-go"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	client := automatio.New("") // reads AUTOMATIO_API_KEY
	task, err := client.RunTask(ctx, automatio.TaskInput{
		Goal: "Which three heat pump makers led the German market in 2025? Name your sources.",
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(task.Status, task.Result)
}
```

| Method | What it does |
|---|---|
| `RunTask` | Starts a task and waits for its result |
| `StartTask`, `GetTask`, `WaitForTask` | The same in steps: start, look, wait |
| `Search` | Searches the web: title, address and a short preview of each page |
| `ReadPage` | Reads one page as Markdown |
| `Screenshot` | Takes a picture of a page and returns a link to it |
| `CheckKey` | Asks whether the key works. Free |

- **A task can take many minutes.** The context ends the wait, not the task: it keeps running, and `WaitForTask` with its id picks it up again. There is no call that cancels a task.
- **Look at `Status`.** A task can also end as `failed`, `cancelled` or `awaiting_input` (the agent asked a question; answer it in a new task with `ConversationID`).
- **A refused call is an `*automatio.Error`** with the status code and a message that says what fixes it.
- **No double work.** A task start that is repeated after a network failure returns the same task. Search, read and screenshot are repeated only when they were refused before they ran.

Calls spend credits of the key's owner. Prices are in the [API documentation](https://automatio.ai/api-docs).

MIT licence. Questions: support@automatio.ai
