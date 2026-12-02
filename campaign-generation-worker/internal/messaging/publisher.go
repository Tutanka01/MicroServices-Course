package messaging

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// Publish errors. A nil error means the broker confirmed the message.
var (
	// ErrUnroutable: no queue matched (mandatory flag); the message is lost.
	ErrUnroutable = errors.New("message returned by the broker: no queue matched")
	// ErrNacked: the broker refused the message, for example a full queue
	// with x-overflow=reject-publish.
	ErrNacked = errors.New("message not confirmed by the broker")
	// ErrChannelClosed: the broker closed the channel, for example
	// ACCESS_REFUSED or a missing exchange. The next publish opens a new channel.
	ErrChannelClosed = errors.New("publisher channel closed by the broker")
)

// Publishing is one outgoing message. It is always persistent, JSON and
// published with the mandatory flag.
type Publishing struct {
	Exchange   string
	RoutingKey string
	// Headers are AMQP headers (for example HeaderRetryDelay).
	Headers       map[string]string
	MessageID     string
	CorrelationID string
	// Type is the AMQP type property (the messageType of the body).
	Type string
	Body []byte
}

// Publisher publishes on one channel in confirm mode. Publishes are
// serialised: each one waits for its confirm, so a returned message can be
// matched with certainty. It is safe for concurrent use.
type Publisher struct {
	conn           *amqp.Connection
	confirmTimeout time.Duration
	appID          string
	now            func() time.Time

	mu      sync.Mutex
	ch      *amqp.Channel
	returns chan amqp.Return
	closed  chan *amqp.Error
}

// NewPublisher opens the publisher channel on conn. appID is the AMQP app-id
// property ("generation-worker").
func NewPublisher(conn *amqp.Connection, confirmTimeout time.Duration, appID string) (*Publisher, error) {
	p := &Publisher{conn: conn, confirmTimeout: confirmTimeout, appID: appID, now: time.Now}
	if err := p.openLocked(); err != nil {
		return nil, err
	}
	return p, nil
}

// openLocked opens a channel in confirm mode. p.mu must be held (or p not shared yet).
func (p *Publisher) openLocked() error {
	ch, err := p.conn.Channel()
	if err != nil {
		return fmt.Errorf("open publisher channel: %w", err)
	}
	if err := ch.Confirm(false); err != nil {
		_ = ch.Close()
		return fmt.Errorf("enable publisher confirms: %w", err)
	}
	// Buffered: the library delivers returns and close notifications from its
	// reader goroutine, which must never block on us.
	p.returns = ch.NotifyReturn(make(chan amqp.Return, 16))
	p.closed = ch.NotifyClose(make(chan *amqp.Error, 1))
	p.ch = ch
	return nil
}

// Publish publishes m and waits for the broker confirm, at most the confirm
// timeout (and never beyond ctx).
func (p *Publisher) Publish(ctx context.Context, m Publishing) error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.ch == nil || p.ch.IsClosed() {
		if err := p.openLocked(); err != nil {
			return err
		}
	}
	p.drainReturns() // leftovers of an earlier, abandoned publish

	headers := amqp.Table{}
	for k, v := range m.Headers {
		headers[k] = v
	}
	dc, err := p.ch.PublishWithDeferredConfirmWithContext(ctx, m.Exchange, m.RoutingKey, true, false, amqp.Publishing{
		Headers:       headers,
		ContentType:   "application/json",
		DeliveryMode:  amqp.Persistent,
		MessageId:     m.MessageID,
		CorrelationId: m.CorrelationID,
		Type:          m.Type,
		AppId:         p.appID,
		Timestamp:     p.now(),
		Body:          m.Body,
	})
	if err != nil {
		return fmt.Errorf("publish %s: %w", m.MessageID, err)
	}

	wctx, cancel := context.WithTimeout(ctx, p.confirmTimeout)
	defer cancel()
	acked, err := dc.WaitContext(wctx)
	if err != nil {
		// The confirm may still come later on this channel: start over on a
		// fresh one so that the next publish is not confused by it.
		p.resetLocked()
		return fmt.Errorf("publish %s: wait for confirm: %w", m.MessageID, err)
	}
	if closeErr := p.closeReasonLocked(); closeErr != nil {
		// Pending confirms of a closed channel are reported as nacks.
		p.resetLocked()
		return fmt.Errorf("publish %s: %w: %w", m.MessageID, ErrChannelClosed, closeErr)
	}
	// RabbitMQ sends basic.return before the confirm of the same message, and
	// the library hands both over in order: the return, if any, is buffered.
	if p.returnedLocked(m.MessageID) {
		return fmt.Errorf("publish %s to %q/%q: %w", m.MessageID, m.Exchange, m.RoutingKey, ErrUnroutable)
	}
	if !acked {
		return fmt.Errorf("publish %s: %w", m.MessageID, ErrNacked)
	}
	return nil
}

// Close closes the publisher channel.
func (p *Publisher) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ch == nil {
		return nil
	}
	err := p.ch.Close()
	p.ch = nil
	if errors.Is(err, amqp.ErrClosed) {
		return nil
	}
	return err
}

// closeReasonLocked returns the reason the broker closed the channel, if it did.
func (p *Publisher) closeReasonLocked() error {
	select {
	case e, ok := <-p.closed:
		if ok && e != nil {
			return e
		}
		return amqp.ErrClosed
	default:
	}
	if p.ch.IsClosed() {
		return amqp.ErrClosed
	}
	return nil
}

func (p *Publisher) returnedLocked(messageID string) bool {
	returned := false
	for {
		select {
		case r, ok := <-p.returns:
			if !ok { // closed with the channel
				return returned
			}
			if r.MessageId == messageID {
				returned = true
			}
		default:
			return returned
		}
	}
}

func (p *Publisher) drainReturns() { p.returnedLocked("") }

// resetLocked drops the current channel; the next publish opens a new one.
func (p *Publisher) resetLocked() {
	if p.ch != nil {
		_ = p.ch.Close()
	}
	p.ch = nil
}
