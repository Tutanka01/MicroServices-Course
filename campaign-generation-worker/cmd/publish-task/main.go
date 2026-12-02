// Command publish-task publishes a task message to RabbitMQ (dev tool).
//
// The broker URL comes from GW_PUBLISH_AMQP_URL, never from a flag (it holds a
// password). By default the message goes to the queue through the default
// exchange, which needs a user allowed to write there (the campaign manager's).
// With -via-retry it goes through campaign.retry with the shortest delay and
// comes back to the queue: the generation-worker user is allowed to do that.
//
// Usage:
//
//	GW_PUBLISH_AMQP_URL=amqp://user:pass@localhost:5672/ \
//	  go run ./cmd/publish-task -file contracts/examples/campaign.generation.requested.json -via-retry
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/messaging"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("publish-task", flag.ContinueOnError)
	fs.SetOutput(stderr)
	file := fs.String("file", "", "JSON task message to publish (required)")
	queue := fs.String("queue", "", "target queue (default: from taskType)")
	viaRetry := fs.Bool("via-retry", false, "publish through campaign.retry (10s tier) instead of the default exchange")
	taskID := fs.String("task-id", "", "override taskId")
	runN := fs.Int("run", 0, "override run")
	attempt := fs.Int("attempt", 0, "override attempt")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *file == "" {
		_, _ = fmt.Fprintln(stderr, "-file is required")
		fs.Usage()
		return 2
	}
	url := os.Getenv("GW_PUBLISH_AMQP_URL")
	if url == "" {
		_, _ = fmt.Fprintln(stderr, "GW_PUBLISH_AMQP_URL is not set")
		return 2
	}

	body, msg, err := prepare(*file, *taskID, *runN, *attempt)
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	target := *queue
	if target == "" {
		if target, err = queueOf(msg); err != nil {
			_, _ = fmt.Fprintln(stderr, err)
			return 1
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, err := messaging.Dial(ctx, messaging.DialConfig{URL: url, Heartbeat: 10 * time.Second, ConnectTimeout: 5 * time.Second, Name: "publish-task"})
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	defer func() { _ = conn.Close() }()
	pub, err := messaging.NewPublisher(conn, 5*time.Second, "publish-task")
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	defer func() { _ = pub.Close() }()

	p := messaging.Publishing{RoutingKey: target, Body: body}
	p.MessageID, _ = msg["messageId"].(string)
	p.CorrelationID, _ = msg["correlationId"].(string)
	p.Type, _ = msg["messageType"].(string)
	if *viaRetry {
		p.Exchange = messaging.ExchangeRetry
		p.Headers = map[string]string{messaging.HeaderRetryDelay: "10s"}
	}
	if err := pub.Publish(ctx, p); err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "published %s (taskId %v, run %v, attempt %v) to %s\n",
		p.MessageID, msg["taskId"], msg["run"], msg["attempt"], target)
	return 0
}

// prepare reads the message, applies the overrides and gives it a new messageId.
func prepare(path, taskID string, run, attempt int) ([]byte, map[string]any, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // dev tool: the path is the user's own argument
	if err != nil {
		return nil, nil, err
	}
	var msg map[string]any
	if err := json.Unmarshal(raw, &msg); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	if taskID != "" {
		msg["taskId"] = taskID
	}
	if run > 0 {
		msg["run"] = run
	}
	if attempt > 0 {
		msg["attempt"] = attempt
	}
	msg["messageId"] = fmt.Sprintf("msg_dev_%d", time.Now().UnixNano())
	body, err := json.Marshal(msg)
	return body, msg, err
}

func queueOf(msg map[string]any) (string, error) {
	switch msg["taskType"] {
	case "TEXT_GENERATION":
		return messaging.QueueGeneration, nil
	case "PACKAGING":
		return messaging.QueuePackage, nil
	}
	return "", errors.New("cannot infer the queue from taskType: use -queue")
}
