// Package email implements the channels.Channel interface for SMTP
// delivery. We build a fresh *email.Email per send so headers and
// recipients don't accumulate across calls, and we set
// List-Unsubscribe / List-Unsubscribe-Post from the per-message
// UnsubscribeURL when the producer supplies one (RFC 8058).
package email

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"

	"github.com/jordan-wright/email"

	"github.com/inful/madhatter/internal/notify/channels"
)

// Channel implements channels.Channel by sending each message over SMTP
// using a fresh *email.Email instance. The Headers field on the
// outbound message is merged into the email's MIME headers so callers
// can add List-Unsubscribe and other RFC 8058 headers without us
// having to know the vocabulary ahead of time.
type Channel struct {
	host     string // "smtp.example.com:587"
	from     string
	identity string
	user     string
	password string
}

// New returns an EmailChannel configured with the given SMTP details.
// host must include the port (e.g. "smtp.example.com:587"); from is
// the From: address (e.g. "MadHatter Rota <noreply@example.com>").
// If user is empty, the channel sends without authentication.
func New(host, from, identity, user, password string) *Channel {
	return &Channel{
		host:     host,
		from:     from,
		identity: identity,
		user:     user,
		password: password,
	}
}

// Name implements channels.Channel.
func (c *Channel) Name() string { return "email" }

// buildMessage assembles the outgoing email: the headers, the body,
// and the per-message headers the producer supplied.
func (c *Channel) buildMessage(msg channels.OutboundMessage) *email.Email {
	m := email.NewEmail()
	m.From = c.from
	m.To = []string{msg.Recipient}
	m.Subject = msg.Subject
	m.Text = []byte(msg.Body)
	m.Headers = textproto.MIMEHeader{}
	// Add per-message headers (e.g. List-Unsubscribe) supplied by
	// the producer. We set the email's Headers map only when there
	// is something to set so the empty-map default doesn't
	// accidentally suppress jordan-wright's default Content-Type.
	if msg.UnsubscribeURL != "" {
		m.Headers.Set("List-Unsubscribe", "<"+msg.UnsubscribeURL+">")
		// RFC 8058 one-click: mail clients can POST to the URL to
		// unsubscribe without opening a browser.
		m.Headers.Set("List-Unsubscribe-Post", "List-Unsubscribe=One-Click")
	}
	for k, v := range msg.Headers {
		m.Headers.Set(k, v)
	}
	return m
}

// Send implements channels.Channel. It builds a fresh *email.Email per
// call so headers and recipients never carry state across sends.
// Errors are returned for the outbox worker to record; transient SMTP
// failures will be retried with backoff.
func (c *Channel) Send(ctx context.Context, msg channels.OutboundMessage) error {
	m := c.buildMessage(msg)

	// Auth: smtp.PlainAuth is a no-op when no fields are set,
	// leaving the underlying client to attempt anonymous
	// delivery. Useful for internal relays.
	//
	// smtp.PlainAuth takes (identity, username, password, host).
	// Per the docs, identity is usually the empty string — the
	// client should "act as username" rather than pass an explicit
	// identity. Some providers (Brevo, Mailgun, SendGrid) require
	// identity to be empty even when the username is itself an
	// email address; passing the username as identity causes
	// 535 5.7.8 Authentication failed at the server.
	var auth smtp.Auth
	if c.user != "" || c.identity != "" || c.password != "" {
		// Use c.identity verbatim; the operator is responsible
		// for setting it (or leaving it empty). Falling back
		// to c.user is what made Brevo break.
		auth = smtp.PlainAuth(c.identity, c.user, c.password, smtpHostOnly(c.host))
	}

	// Respect ctx so the worker can shut down promptly.
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("email: send: %w", err)
	}

	raw, err := m.Bytes()
	if err != nil {
		return fmt.Errorf("email: build message: %w", err)
	}
	from, err := mail.ParseAddress(c.from)
	if err != nil {
		return fmt.Errorf("email: bad from address %q: %w", c.from, err)
	}
	to, err := mail.ParseAddress(msg.Recipient)
	if err != nil {
		return fmt.Errorf("email: bad recipient %q: %w", msg.Recipient, err)
	}

	// The message is sent over a connection with a deadline, not with
	// email.Send. net/smtp dials without a timeout and sets no
	// deadline, so a relay that accepts the connection and never
	// answers blocks forever — and the outbox worker sends one message
	// at a time, so one hung relay stopped every notification with no
	// log line.
	if err := sendWithDeadline(ctx, c.host, auth, from.Address, []string{to.Address}, raw, sendTimeout); err != nil {
		// 535 5.7.8 from a provider like Brevo almost always
		// means the auth identity was wrong. Surface the host
		// (but not the password) in the log path so the
		// operator can match the error to their SMTP provider's
		// docs without grepping the outbox for the host string.
		return fmt.Errorf("email: send to %s: %w", c.host, err)
	}
	return nil
}

// sendTimeout bounds the whole SMTP conversation: the dial, the
// greeting, the TLS handshake, the authentication and the message
// transfer. It is longer than a normal relay round-trip and short
// enough that a hung relay cannot wedge the worker for the whole
// retry window.
const sendTimeout = 30 * time.Second

// sendWithDeadline runs the SMTP conversation over a connection with
// a deadline on every step. It is the equivalent of net/smtp's
// SendMail with the timeouts SendMail does not have.
func sendWithDeadline(ctx context.Context, addr string, auth smtp.Auth, from string, to []string, msg []byte, timeout time.Duration) error {
	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("dial: %w", err)
	}
	defer func() { _ = conn.Close() }()

	// One deadline for the whole conversation; it is refreshed before
	// the data transfer, which is the slow part.
	_ = conn.SetDeadline(time.Now().Add(timeout))

	// The host goes in without the port, like net/smtp's Dial does:
	// smtp.PlainAuth only allows credentials over an unencrypted
	// connection when the server name is exactly "localhost" or
	// "127.0.0.1", and a name with the port in it fails that check.
	client, err := smtp.NewClient(conn, smtpHostOnly(addr))
	if err != nil {
		return fmt.Errorf("smtp: %w", err)
	}
	defer func() { _ = client.Close() }()

	if err := smtpHandshake(client, addr, auth); err != nil {
		return err
	}
	if err := smtpEnvelope(client, from, to); err != nil {
		return err
	}

	_ = conn.SetDeadline(time.Now().Add(timeout))
	if err := smtpBody(client, msg); err != nil {
		return err
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("quit: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("send: %w", err)
	}
	return nil
}

// smtpHandshake says hello, upgrades to TLS when the server offers
// it, and authenticates.
func smtpHandshake(client *smtp.Client, addr string, auth smtp.Auth) error {
	if err := client.Hello("localhost"); err != nil {
		return fmt.Errorf("hello: %w", err)
	}
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err := client.StartTLS(&tls.Config{ServerName: smtpHostOnly(addr)}); err != nil {
			return fmt.Errorf("starttls: %w", err)
		}
	}
	if auth != nil {
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("auth: %w", err)
		}
	}
	return nil
}

// smtpEnvelope names the sender and the recipients.
func smtpEnvelope(client *smtp.Client, from string, to []string) error {
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("mail: %w", err)
	}
	for _, recipient := range to {
		if err := client.Rcpt(recipient); err != nil {
			return fmt.Errorf("rcpt: %w", err)
		}
	}
	return nil
}

// smtpBody writes the message body and closes the data stream.
func smtpBody(client *smtp.Client, msg []byte) error {
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("data: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("close: %w", err)
	}
	return nil
}

// smtpHostOnly returns the host portion of a "host:port" SMTP
// destination, for the smtp.PlainAuth constructor.
func smtpHostOnly(addr string) string {
	i := strings.LastIndex(addr, ":")
	if i < 0 {
		return addr
	}
	return addr[:i]
}
