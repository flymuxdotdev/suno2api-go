package biz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/flymuxdotdev/suno2api-go/internal/conf"
	"github.com/flymuxdotdev/suno2api-go/internal/pkg/secure"
)

// Email is one outgoing message. HTML is optional; Text is always sent so
// clients that do not render HTML still get the content.
type Email struct {
	To      []string
	Subject string
	Text    string
	HTML    string
}

// Mailer delivers email now. It is implemented in data (SMTP, or a console
// logger for development) and used by the mail worker; usecases enqueue
// through MailQueue instead.
type Mailer interface {
	Send(ctx context.Context, email *Email) error
}

// MailQueue hands an email to the background worker, which sends it and
// retries on failure. Enqueueing is fast and does not depend on the mail
// server, so a reply's timing does not reveal whether mail went out.
type MailQueue interface {
	EnqueueEmail(ctx context.Context, email *Email) error
}

// Background task types (asynq), shared by whoever enqueues and the worker.
const (
	TaskSendEmail           = "email:send"
	TaskPruneSessionIndexes = "maintenance:prune_session_indexes"
	TaskSweepExpiredProxies = "suno:sweep_expired_proxies"
)

// MailUsecase sends queued email; the worker calls it.
type MailUsecase struct {
	mailer Mailer
	box    *secure.Box
}

// NewMailUsecase sends queued mail; box opens what the queue sealed
// (NewMailBox).
func NewMailUsecase(mailer Mailer, box *secure.Box) *MailUsecase {
	return &MailUsecase{mailer: mailer, box: box}
}

// Send delivers one email. An error makes the worker retry it later.
func (uc *MailUsecase) Send(ctx context.Context, e *Email) error {
	return uc.mailer.Send(ctx, e)
}

// SendQueued opens a queued email and delivers it. A payload that cannot be
// opened never will be: ErrMailPayloadUnreadable says so, for the worker not
// to retry it.
func (uc *MailUsecase) SendQueued(ctx context.Context, payload []byte) error {
	e, err := OpenEmail(uc.box, payload)
	if err != nil {
		return err
	}
	return uc.Send(ctx, e)
}

// ErrMailPayloadUnreadable is a queued email that cannot be opened.
var ErrMailPayloadUnreadable = errors.New("queued email cannot be read")

// NewMailBox derives the box that seals mail while it waits in the queue.
// Reset and verification links are live credentials, and the queue keeps
// a message in Redis for up to a day of retries and then archives it: sealed,
// a dump of Redis does not hand them out, as the auth state's hashed tokens
// do not.
func NewMailBox(c *conf.Auth) (*secure.Box, error) {
	box, err := secure.NewBox(c.GetSecretKey(), "suno2api:mail-queue")
	if err != nil {
		return nil, fmt.Errorf("auth.secret_key (set SUNO2API_AUTH_SECRET_KEY): %w", err)
	}
	return box, nil
}

// SealEmail is the queue payload of an email.
func SealEmail(box *secure.Box, e *Email) ([]byte, error) {
	raw, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	return []byte(box.Seal(string(raw))), nil
}

// OpenEmail reads a payload SealEmail made.
func OpenEmail(box *secure.Box, payload []byte) (*Email, error) {
	raw, err := box.Open(string(payload))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMailPayloadUnreadable, err)
	}
	var e Email
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMailPayloadUnreadable, err)
	}
	return &e, nil
}
