package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Zeyad-Azima/CodingAgentCenter/internal/ids"
)

// telegramAPI is the Telegram Bot API base (tests point it elsewhere).
var telegramAPI = "https://api.telegram.org"

// One line, no control characters: titles end up in HTTP and mail headers.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
}

func (s *Server) alertLink(m alertMsg) string {
	if s.cfg.PublicURL == "" || m.Link == "" {
		return ""
	}
	return strings.TrimRight(s.cfg.PublicURL, "/") + m.Link
}

func (m alertMsg) heading() string {
	switch {
	case m.Resolved:
		return "Resolved: " + oneLine(m.Title)
	default:
		return oneLine(m.Title)
	}
}

func (a *alerter) text(m alertMsg) string {
	var b strings.Builder
	b.WriteString(m.Body)
	if link := a.s.alertLink(m); link != "" {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(link)
	}
	return b.String()
}

// deliverTo sends one message to one channel.
func (a *alerter) deliverTo(ch AlertChannel, m alertMsg) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	title, body := m.heading(), a.text(m)
	switch ch.Kind {
	case "ntfy":
		h := http.Header{}
		h.Set("Title", mime.BEncoding.Encode("utf-8", title))
		prio, tags := "default", "warning"
		switch {
		case m.Resolved:
			prio, tags = "low", "white_check_mark"
		case m.Test:
			prio, tags = "low", "bell"
		case m.Severity == "error":
			prio, tags = "high", "rotating_light"
		}
		h.Set("Priority", prio)
		h.Set("Tags", tags)
		if link := a.s.alertLink(m); link != "" {
			h.Set("Click", link)
		}
		if ch.Token != "" {
			h.Set("Authorization", "Bearer "+ch.Token)
		}
		if body == "" {
			body = title
		}
		return a.post(ctx, ch.URL, "text/plain; charset=utf-8", []byte(body), h)
	case "discord":
		return a.postJSON(ctx, ch.URL, map[string]any{
			"username": "CodingAgentCenter", "content": clip("**"+title+"**\n"+body, 1900),
			"allowed_mentions": map[string]any{"parse": []string{}},
		})
	case "slack":
		return a.postJSON(ctx, ch.URL, map[string]any{"text": clip("*"+title+"*\n"+body, 3500)})
	case "telegram":
		u := telegramAPI + "/bot" + ch.Token + "/sendMessage"
		return a.postJSON(ctx, u, map[string]any{"chat_id": ch.ChatID, "text": clip(title+"\n\n"+body, 4000), "disable_web_page_preview": true})
	case "webhook":
		state := "firing"
		if m.Resolved {
			state = "resolved"
		} else if m.Test {
			state = "test"
		}
		return a.postJSON(ctx, ch.URL, map[string]any{
			"source": "codingagentcenter", "state": state, "key": m.Key, "kind": m.Kind, "severity": m.Severity,
			"title": m.Title, "message": m.Body, "url": a.s.alertLink(m), "at": time.Now().UTC().Format(time.RFC3339),
		})
	case "email":
		return sendMail(ctx, ch, "[CodingAgentCenter] "+title, body)
	}
	return fmt.Errorf("unknown channel kind %q", ch.Kind)
}

func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	r := []rune(s[:n])
	return string(r[:len(r)-1]) + "…"
}

func (a *alerter) postJSON(ctx context.Context, u string, v any) error {
	b, _ := json.Marshal(v)
	return a.post(ctx, u, "application/json", b, nil)
}

// post sends a request and turns failures into messages that never repeat the
// URL: Discord, Slack and Telegram URLs carry their secret in the path.
func (a *alerter) post(ctx context.Context, u, ctype string, body []byte, h http.Header) error {
	pu, err := url.Parse(u)
	if err != nil {
		return errors.New("invalid URL")
	}
	host := pu.Host
	req, err := http.NewRequestWithContext(ctx, "POST", u, bytes.NewReader(body))
	if err != nil {
		return errors.New("invalid URL")
	}
	for k, v := range h {
		req.Header[k] = v
	}
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("User-Agent", "CodingAgentCenter")
	resp, err := a.client.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("couldn't reach %s: %v", host, err)
	}
	defer resp.Body.Close()
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
	if resp.StatusCode/100 == 2 {
		return nil
	}
	msg := strings.TrimSpace(string(snippet))
	var j struct {
		Description string `json:"description"` // Telegram
		Message     string `json:"message"`     // Discord
		Error       string `json:"error"`       // ntfy
	}
	if json.Unmarshal(snippet, &j) == nil {
		for _, v := range []string{j.Description, j.Message, j.Error} {
			if v != "" {
				msg = v
				break
			}
		}
	}
	if len(msg) > 200 || strings.Contains(msg, "<") {
		msg = ""
	}
	if msg != "" {
		msg = " (" + msg + ")"
	}
	switch resp.StatusCode {
	case 401, 403:
		return fmt.Errorf("%s refused the request with %d: check the token or URL%s", host, resp.StatusCode, msg)
	case 404:
		return fmt.Errorf("%s answered 404: the URL or chat ID is wrong%s", host, msg)
	}
	return fmt.Errorf("%s answered %d%s", host, resp.StatusCode, msg)
}

// sendMail delivers a plain-text email over SMTP (STARTTLS, TLS, or plain for
// a local relay). Passwords are only sent over an encrypted connection.
func sendMail(ctx context.Context, ch AlertChannel, subject, body string) error {
	from, err := mail.ParseAddress(ch.From)
	if err != nil {
		return errors.New("invalid From address")
	}
	to, err := mail.ParseAddressList(ch.To)
	if err != nil || len(to) == 0 {
		return errors.New("invalid To address")
	}
	addr := net.JoinHostPort(ch.Host, strconv.Itoa(ch.Port))
	d := &net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	tlsCfg := &tls.Config{ServerName: ch.Host, MinVersion: tls.VersionTLS12}
	if ch.Security == "tls" {
		conn, err = (&tls.Dialer{NetDialer: d, Config: tlsCfg}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("couldn't connect to %s: %v", addr, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	c, err := smtp.NewClient(conn, ch.Host)
	if err != nil {
		conn.Close()
		return fmt.Errorf("%s isn't answering as a mail server: %v", addr, err)
	}
	defer c.Close()
	if err := c.Hello("codingagentcenter.local"); err != nil {
		return err
	}
	if ch.Security == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("%s doesn't offer STARTTLS; pick TLS (usually port 465) or None for a local relay", addr)
		}
		if err := c.StartTLS(tlsCfg); err != nil {
			return fmt.Errorf("STARTTLS failed: %v", err)
		}
	}
	if ch.Username != "" {
		if ch.Security == "none" {
			return errors.New("won't send a password over an unencrypted connection; choose STARTTLS or TLS")
		}
		if err := c.Auth(smtp.PlainAuth("", ch.Username, ch.Password, ch.Host)); err != nil {
			return fmt.Errorf("sign-in failed: %v", err)
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return fmt.Errorf("sender refused: %v", err)
	}
	for _, t := range to {
		if err := c.Rcpt(t.Address); err != nil {
			return fmt.Errorf("recipient %s refused: %v", t.Address, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	var hdr strings.Builder
	toList := make([]string, len(to))
	for i, t := range to {
		toList[i] = t.String()
	}
	fmt.Fprintf(&hdr, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@codingagentcenter>\r\n",
		from.String(), strings.Join(toList, ", "), mime.QEncoding.Encode("utf-8", oneLine(subject)), time.Now().Format(time.RFC1123Z), ids.Token(12))
	hdr.WriteString("MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\nAuto-Submitted: auto-generated\r\n\r\n")
	if _, err := io.WriteString(w, hdr.String()); err != nil {
		return err
	}
	qp := quotedprintable.NewWriter(w)
	qp.Write([]byte(strings.ReplaceAll(body, "\n", "\r\n") + "\r\n"))
	qp.Close()
	if err := w.Close(); err != nil {
		return fmt.Errorf("message refused: %v", err)
	}
	return c.Quit()
}
