package daily

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"regexp"
	"strings"
	"time"
)

type Rule struct {
	Company   string `json:"company"`
	Recipient string `json:"recipient"`
}
type Authorization struct {
	Sender   string `json:"sender"`
	Password string `json:"password"`
	Rules    []Rule `json:"rules"`
	Confirm  bool   `json:"confirm"`
}

func (Authorization) Format(s fmt.State, _ rune) {
	_, _ = io.WriteString(s, "[redacted authorization]")
}

// Only in process memory, independently of the read-only job alert connector.
// Every restart, pause or settings change requires fresh authorization.
type permission struct {
	sender           string
	password         []byte
	rules            []Rule
	resumeID, digest string
}

func (permission) Format(s fmt.State, _ rune) { _, _ = io.WriteString(s, "[redacted permission]") }

var (
	mailbox           = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.+-]{0,63}@[a-zA-Z0-9.-]+\.[a-zA-Z]{2,63}$`)
	passwordPattern   = regexp.MustCompile(`^[a-zA-Z0-9]{16}$`)
	emailLine         = regexp.MustCompile(`(?i)^(?:to apply[, :] +|apply by |please )?(?:send(?:ing)?|e-?mail(?:ing)?|submit(?:ting)?) (?:us )?(?:(?:your|a) )?(?:pdf )?(?:resume|résumé|cv)(?: \(pdf\))? to:? +([a-z0-9_.+-]+@[a-z0-9.-]+\.[a-z]{2,63})[.!]?$`)
	extraRequirements = regexp.MustCompile(`(?i)\b(subject|subject line|attach|include|provide|answer|submit|upload|send|e-?mail|cover(ing)? letter|motivation|references?|transcript|portfolio|sample|assessment|test|application form|deadline|apply (?:online|before|by|through|using|via|here|at)|do not|don't|no longer|closed|expired|salary|compensation|relocat\w*|sponsor\w*|citizen\w*|visa|authori[zs]ation|clearance|must be|certificate|questionnaire|consent|work permit|eligibility|eligible|residency|not accepting|no more|no applications|no unsolicited|no agencies|referral|quote|mention|attach(?:ment)?s?|reference number|job (?:id|code)|additional documents|https?)\b|[?@]`)
)

func validAddress(s string) bool {
	a, e := mail.ParseAddress(s)
	return e == nil && len(s) <= 254 && mailbox.MatchString(s) && a.Address == s && !strings.Contains(s, "..")
}

func approve(a *Authorization, c Settings, f Facts, pdf []byte, senderDomain string) (*permission, error) {
	if a == nil || !a.Confirm || !c.Enabled || c.ResumeID == "" || len(pdf) == 0 || !validAddress(a.Sender) || !strings.HasSuffix(strings.ToLower(a.Sender), "@"+senderDomain) || !strings.EqualFold(f.Email, a.Sender) || !plain(f.Name, 160) || f.Name == "" || len(a.Rules) == 0 || len(a.Rules) > 10 {
		return nil, ErrAuthorization
	}
	secret := strings.ReplaceAll(a.Password, " ", "")
	if !passwordPattern.MatchString(secret) {
		return nil, ErrAuthorization
	}
	seen := map[string]bool{}
	for _, r := range a.Rules {
		name := strings.ToLower(strings.TrimSpace(r.Company))
		if name == "" || !plain(r.Company, 160) || seen[name] || !validAddress(r.Recipient) || strings.EqualFold(r.Recipient, a.Sender) {
			return nil, ErrAuthorization
		}
		seen[name] = true
	}
	return &permission{sender: a.Sender, password: []byte(secret), rules: append([]Rule(nil), a.Rules...), resumeID: c.ResumeID, digest: hash(string(pdf))}, nil
}

// Recognize a complete, positive application instruction on its own line.
// An address found in a footer or in contact information is never enough.
func emailInstruction(raw string) (recipient string, simple bool) {
	simple = true
	for line := range strings.Lines(raw) {
		line = strings.TrimLeft(strings.TrimSpace(line), "-*• ")
		if m := emailLine.FindStringSubmatch(line); m != nil && validAddress(m[1]) {
			if recipient != "" {
				return "", false
			}
			recipient = m[1]
		} else if extraRequirements.MatchString(line) {
			simple = false
		}
	}
	return recipient, recipient != "" && simple
}
func draftMail(j Source, f Facts) (string, string, string, bool) {
	to, simple := emailInstruction(j.Text)
	if to == "" || f.Name == "" || !plain(f.Name, 160) || !plain(j.Title, 180) || !plain(j.Company, 160) {
		return "", "", "", false
	}
	subject := "Application for " + j.Title
	body := "Hello " + j.Company + " hiring team,\n\nI'm applying for the " + j.Title + " position. I've attached my resume for your consideration.\n\nThank you,\n" + f.Name
	return to, subject, body, simple
}
func (p *permission) allows(j Source, c Settings, f Facts, i *Item) bool {
	if p == nil || !c.Enabled || !strings.EqualFold(f.Email, p.sender) || c.ResumeID != p.resumeID || i.ResumeID != p.resumeID ||
		j.Status != "preparing" || j.Applied || j.Decision != "apply" || j.Digest != i.Digest || i.JobID != j.ID ||
		i.Company != j.Company || i.Title != j.Title || i.Status != "ready" || i.Greenhouse ||
		j.ResumeID != "" && j.ResumeID != p.resumeID {
		return false
	}
	to, subject, body, simple := draftMail(j, f)
	return i.Recipient == to && i.Subject == subject && i.Body == body && mailKind(j, i.Questions, simple) == i.MailKind && p.canOffer(*i)
}

type sendResult int

const (
	refused sendResult = iota
	unknown
	accepted
)
const smtpHost = "smtp.gmail.com"

func writeEncoded(out io.Writer, raw []byte) error {
	for len(raw) > 0 {
		n := min(57, len(raw))
		if _, e := io.WriteString(out, base64.StdEncoding.EncodeToString(raw[:n])+"\r\n"); e != nil {
			return e
		}
		raw = raw[n:]
	}
	return nil
}
func message(sender string, i *Item, pdf []byte, now time.Time) ([]byte, error) {
	content := i.emailBody()
	if content == "" || !validAddress(sender) || !validAddress(i.Recipient) || !plain(i.Subject, 256) || len(content) > 4096 || !bytes.HasPrefix(pdf, []byte("%PDF-")) || len(pdf) > 8<<20 {
		return nil, ErrInvalid
	}
	var buf bytes.Buffer
	parts := multipart.NewWriter(&buf)
	fmt.Fprintf(&buf, "From: %s\r\nTo: %s\r\nDate: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%q\r\n\r\n", sender, i.Recipient, now.Format(time.RFC1123Z), mime.QEncoding.Encode("UTF-8", i.Subject), parts.Boundary())
	body, err := parts.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/plain; charset=utf-8"}, "Content-Transfer-Encoding": {"base64"}})
	if err != nil || writeEncoded(body, []byte(strings.ReplaceAll(content, "\n", "\r\n"))) != nil {
		return nil, ErrInvalid
	}
	file, err := parts.CreatePart(textproto.MIMEHeader{"Content-Type": {"application/pdf"}, "Content-Disposition": {`attachment; filename="Resume.pdf"`}, "Content-Transfer-Encoding": {"base64"}})
	if err != nil || writeEncoded(file, pdf) != nil || parts.Close() != nil {
		return nil, ErrInvalid
	}
	return buf.Bytes(), nil
}

func deliver(ctx context.Context, p *permission, to string, raw []byte) sendResult {
	if !strings.HasSuffix(strings.ToLower(p.sender), "@gmail.com") {
		return refused
	}
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	dial := tls.Dialer{NetDialer: &net.Dialer{Timeout: 7 * time.Second}, Config: &tls.Config{ServerName: smtpHost, MinVersion: tls.VersionTLS12}}
	conn, e := dial.DialContext(ctx, "tcp", smtpHost+":465")
	if e != nil {
		return refused
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if conn.SetDeadline(deadline) != nil {
		return refused
	}
	client, e := smtp.NewClient(conn, smtpHost)
	if e != nil {
		return refused
	}
	defer client.Close()
	return transmit(client, smtp.PlainAuth("", p.sender, string(p.password), smtpHost), p.sender, to, raw)
}
func transmit(client *smtp.Client, auth smtp.Auth, sender, to string, raw []byte) sendResult {
	if client.Auth(auth) != nil || client.Mail(sender) != nil || client.Rcpt(to) != nil {
		return refused
	}
	writer, e := client.Data()
	if e != nil {
		return refused
	}
	if _, e = writer.Write(raw); e != nil {
		return unknown
	}
	// Only a successful end-of-DATA reply counts. A missing reply could mean
	// the server already accepted the message, even when the UI was closed.
	if writer.Close() != nil {
		return unknown
	}
	return accepted
}
