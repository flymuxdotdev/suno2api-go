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

// Mailer delivers email. It is implemented in data (SMTP, or a console
// logger for development). Send blocks until the server accepted the message,
// so request handlers should not call it inline when the reply must be fast
// or must not reveal whether sending happened.
type Mailer interface {
	Send(ctx context.Context, email *Email) error
}
