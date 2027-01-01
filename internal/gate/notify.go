package gate

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/smtp"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"

	"github.com/tarikbc/KnurlOS/words"
)

type notification struct {
	ID    string `json:"id"`
	At    int64  `json:"at"`
	Title string `json:"title"`
	Body  string `json:"body"`
	Path  string `json:"path"`
}

func notice(transition, id, path string, at time.Time) notification {
	msg := notification{ID: id, Path: path, At: at.UnixMilli()}
	switch transition {
	case "test":
		msg.ID = "test"
		msg.Title = words.T("alert.test.title")
		msg.Body = words.T("alert.test.text")
	case "open":
		msg.Title = words.T("alert.open.title")
		msg.Body = words.T("alert.open.text")
	case "resolved":
		msg.Title = words.T("alert.resolved.title")
		msg.Body = words.T("alert.resolved.text")
	}
	return msg
}

func (d *Delivery) send(ctx context.Context, r recipient, keys vapidKeys, msg notification) string {
	if ctx.Err() != nil {
		return "unreachable"
	}
	if r.Channel.Kind == "email" {
		return d.mail(ctx, r, msg)
	}
	if r.Domain == "" || r.Domain != d.name() {
		return "expired"
	}
	data, err := json.Marshal(msg)
	if err != nil {
		return "rejected"
	}
	sub := r.Settings.Subscription
	response, err := webpush.SendNotificationWithContext(ctx, data, &webpush.Subscription{
		Endpoint: sub.Endpoint, Keys: webpush.Keys{Auth: sub.Keys.Auth, P256dh: sub.Keys.P256dh},
	}, &webpush.Options{
		HTTPClient: d.net.client(), Subscriber: "https://" + r.Domain,
		VAPIDPrivateKey: keys.PrivateKey, VAPIDPublicKey: keys.PublicKey,
		Topic: msg.ID, TTL: 300,
	})
	if err != nil {
		return "unreachable"
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone {
		return "expired"
	}
	return accepted(response.StatusCode)
}

func accepted(status int) string {
	switch {
	case status >= 200 && status < 300:
		return ""
	case status == http.StatusTooManyRequests:
		return "limited"
	case status >= 500 || status == http.StatusRequestTimeout:
		return "unreachable"
	default:
		return "rejected"
	}
}

// SMTP submission always starts with TLS. No opportunistic STARTTLS and
// no authentication before verifying the peer against the configured host.
func (d *Delivery) mail(ctx context.Context, r recipient, msg notification) string {
	s := r.Settings
	raw, err := d.net.connect(ctx, "tcp", net.JoinHostPort(s.Host, "465"))
	if err != nil {
		return "unreachable"
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	if err := raw.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return "unreachable"
	}
	conn := tls.Client(raw, &tls.Config{ServerName: s.Host, RootCAs: d.net.roots, MinVersion: tls.VersionTLS12})
	if err := conn.HandshakeContext(ctx); err != nil {
		return "unreachable"
	}
	client, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		return "unreachable"
	}
	defer client.Close()
	if err := client.Auth(smtp.PlainAuth("", s.Username, s.AppPassword, s.Host)); err != nil {
		return "rejected"
	}
	if client.Mail(s.Username) != nil || client.Rcpt(s.To) != nil {
		return "rejected"
	}
	body, err := client.Data()
	if err != nil {
		return "rejected"
	}
	text := "From: " + s.Username + "\r\nTo: " + s.To + "\r\nDate: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\nSubject: " + msg.Title +
		"\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n" + msg.Body + "\r\n"
	if _, err := io.WriteString(body, text); err != nil || body.Close() != nil {
		return "unreachable"
	}
	// The server acknowledged the final DATA. A failed QUIT must not send
	// another copy of the same email.
	_ = client.Quit()
	return ""
}
