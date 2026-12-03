package app

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"

	amqp "github.com/rabbitmq/amqp091-go"

	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/client"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/messaging"
	"github.com/Tutanka01/MicroServices-Course/campaign-generation-worker/internal/task"
)

// deliveryAck settles one AMQP delivery (task.Acknowledger).
type deliveryAck struct{ d amqp.Delivery }

func (a deliveryAck) Ack() error              { return a.d.Ack(false) }
func (a deliveryAck) Nack(requeue bool) error { return a.d.Nack(false, requeue) }

// errNotConnected is the publish error while no connection is open: the
// processor retries the publish within its budget, so a task in progress
// survives a short broker outage.
var errNotConnected = errors.New("rabbitmq not connected")

// publisher adapts the messaging.Publisher of the current connection to
// task.Publisher. It is swapped on each (re)connection.
type publisher struct {
	p atomic.Pointer[messaging.Publisher]
}

func (p *publisher) set(pub *messaging.Publisher) { p.p.Store(pub) }

func (p *publisher) current() (*messaging.Publisher, error) {
	if pub := p.p.Load(); pub != nil {
		return pub, nil
	}
	return nil, errNotConnected
}

func (p *publisher) PublishResult(ctx context.Context, m task.Message) error {
	pub, err := p.current()
	if err != nil {
		return err
	}
	return pub.Publish(ctx, messaging.Publishing{
		Exchange:      messaging.ExchangeResults,
		RoutingKey:    messaging.ResultsRoutingKey,
		MessageID:     m.MessageID,
		CorrelationID: m.CorrelationID,
		Body:          m.Body,
	})
}

func (p *publisher) PublishRetry(ctx context.Context, m task.Message, r task.Retry) error {
	pub, err := p.current()
	if err != nil {
		return err
	}
	return pub.Publish(ctx, messaging.Publishing{
		Exchange:   messaging.ExchangeRetry,
		RoutingKey: r.Queue, // the retry queue dead-letters the copy back to it
		Headers: map[string]string{
			messaging.HeaderRetryDelay: string(r.Delay),
			// Dead-lettering keeps the headers: the copy comes back with it.
			task.HeaderDeferrals: strconv.Itoa(r.Deferrals),
		},
		MessageID:     m.MessageID,
		CorrelationID: m.CorrelationID,
		Body:          m.Body,
	})
}

// fileStore adapts client.FileService to task.Files and task.FileSource.
type fileStore struct{ fs *client.FileService }

func (f fileStore) Upload(ctx context.Context, u task.Upload) (task.StoredFile, error) {
	stored, err := f.fs.Upload(ctx, client.Upload{
		CompanyID:   u.CompanyID,
		CampaignID:  u.CampaignID,
		TaskID:      u.TaskID,
		Run:         u.Run,
		Kind:        string(u.Kind),
		Filename:    u.Filename,
		ContentType: u.ContentType,
		Body:        u.Body,
		Size:        u.Size,
		SHA256:      u.SHA256,
	})
	if err != nil {
		return task.StoredFile{}, err
	}
	return task.StoredFile{
		FileID:      stored.FileID,
		CompanyID:   stored.CompanyID,
		ContentType: stored.ContentType,
		SizeBytes:   stored.SizeBytes,
		SHA256:      stored.SHA256,
	}, nil
}

func (f fileStore) Download(ctx context.Context, fileID string, owner task.FileOwner, limit int64) (task.FileContent, error) {
	c, err := f.fs.Download(ctx, fileID, client.Owner{
		CompanyID:  owner.CompanyID,
		CampaignID: owner.CampaignID,
		TaskID:     owner.TaskID,
	}, limit)
	if err != nil {
		return task.FileContent{}, err
	}
	return task.FileContent{Body: c.Body, ContentType: c.ContentType, Size: c.Size, SHA256: c.SHA256}, nil
}
