package automatio_test

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/automatio-co/automatio-go"
)

func ExampleClient_RunTask() {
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
