package biz

import "context"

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
}

func NewMailUsecase(mailer Mailer) *MailUsecase {
	return &MailUsecase{mailer: mailer}
}

// Send delivers one email. An error makes the worker retry it later.
func (uc *MailUsecase) Send(ctx context.Context, e *Email) error {
	return uc.mailer.Send(ctx, e)
}
