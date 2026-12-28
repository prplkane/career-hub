package daily

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"testing"
	"time"
)

const instruction = "We build observability tools.\nTo apply, send your resume to jobs@example.test."

func arm(t *testing.T, s *Service) View {
	t.Helper()
	c := Settings{Enabled: true, Limit: 3, ResumeID: "resume_a", Titles: "Engineer"}
	act(t, s, Request{Action: "configure", Settings: &c})
	a := Authorization{Confirm: true, Sender: "synthetic.sender@example.test", Password: strings.Repeat("z", 16), Rules: []Rule{{Company: "Example Firm", Recipient: "jobs@example.test"}}}
	v := act(t, s, Request{Action: "arm", Authorization: &a})
	if !v.Armed || len(v.Allowlist) != 1 || strings.Contains(fmt.Sprint(a), a.Password) {
		t.Fatal("authorization")
	}
	return v
}

func TestDeliveryGates(t *testing.T) {
	for name, mutate := range map[string]func(*fixtures){
		"explicit intent required": func(f *fixtures) { f.data[0].Decision = "consider" },
		"another employer":         func(f *fixtures) { f.data[0].Company = "Different Company" },
		"recipient mismatch":       func(f *fixtures) { f.data[0].Text = strings.ReplaceAll(instruction, "jobs@", "other@") },
		"unrelated address":        func(f *fixtures) { f.data[0].Text = "For assistance contact jobs@example.test." },
		"second address":           func(f *fixtures) { f.data[0].Text += "\nContact support@example.test for questions." },
		"custom subject":           func(f *fixtures) { f.data[0].Text += "\nUse job ID 432 in the subject." },
		"assessment":               func(f *fixtures) { f.data[0].Text += "\nComplete a coding assessment." },
		"extra document":           func(f *fixtures) { f.data[0].Text += "\nA cover letter is required." },
		"negative instruction":     func(f *fixtures) { f.data[0].Text = "Do not send your resume to jobs@example.test." },
		"multiple instructions":    func(f *fixtures) { f.data[0].Text += "\n" + instruction },
		"question":                 func(f *fixtures) { f.data[0].Text += "\nWhat motivates you?" },
		"posting changed":          func(f *fixtures) { f.data[0].Status = "applied" },
		"selected resume mismatch": func(f *fixtures) { f.data[0].ResumeID = "other" },
		"profile changed":          func(f *fixtures) { f.profile.Email = "other@example.test" },
		"file changed":             func(f *fixtures) { f.pdf = "%PDF-changed" },
		"newline injection":        func(f *fixtures) { f.data[0].Title = "Engineer\r\nBcc: x@example.test" },
	} {
		t.Run(name, func(t *testing.T) {
			f := fixture()
			f.job("one", instruction)
			s := f.service()
			arm(t, s)
			mutate(f)
			act(t, s, Request{Action: "run"})
			if f.sends != 0 || f.recorded != 0 {
				t.Fatal("unexpected send")
			}
		})
	}
}

func TestDeliveryIntentAndReconciliation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		result   sendResult
		noRecord bool
		status   string
		records  int
	}{
		{"accepted", accepted, false, "submitted", 1}, {"uncertain", unknown, false, "uncertain", 0},
		{"refused", refused, false, "blocked", 0}, {"ledger recovery", accepted, true, "sent", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fixture()
			f.delivery = tc.result
			f.noRecord = tc.noRecord
			f.job("one", instruction)
			s := f.service()
			arm(t, s)
			v := act(t, s, Request{Action: "tick"})
			if f.sends != 1 || f.recorded != tc.records || len(v.Items) != 1 || v.Items[0].Status != tc.status {
				t.Fatalf("delivery %d, records %d, status %s", f.sends, f.recorded, v.Items[0].Status)
			}
			if bytes.Contains(f.file.raw, []byte(strings.Repeat("z", 16))) || bytes.Contains(f.file.raw, []byte("synthetic.sender@example.test")) {
				t.Fatal("secret or permission persisted")
			}
			s = f.service()
			if act(t, s, Request{Action: "view"}).Armed {
				t.Fatal("authorization persisted")
			}
			arm(t, s)
			act(t, s, Request{Action: "tick"})
			if tc.result == refused {
				act(t, s, Request{Action: "retry", JobID: "one"})
			}
			if f.sends != 1 {
				t.Fatal("replayed delivery")
			}
		})
	}
}
func TestInterruptedSendIsNeverRetried(t *testing.T) {
	f := fixture()
	f.job("one", instruction)
	s := f.service()
	v := arm(t, s)
	f.file.failWhen = `"status":"sent"`
	if _, err := s.Run(t.Context(), Request{Action: "tick", Revision: v.Revision}); err != ErrUnavailable {
		t.Fatal("expected interrupted receipt")
	}
	f.file.failWhen = ""
	s = f.service()
	arm(t, s)
	v = act(t, s, Request{Action: "tick"})
	if f.sends != 1 || f.recorded != 0 || v.Items[0].Status != "uncertain" || v.Armed {
		t.Fatal("missing receipt must not cause a resend or leave delivery enabled")
	}
}
func TestRevocation(t *testing.T) {
	for _, a := range []string{"pause", "disarm", "configure"} {
		f := fixture()
		f.job("one", instruction)
		s := f.service()
		v := arm(t, s)
		previous := s.armed.password
		v = act(t, s, Request{Action: a, Settings: &v.Settings})
		act(t, s, Request{Action: "run"})
		if f.sends != 0 || v.Armed || !bytes.Equal(previous, make([]byte, len(previous))) {
			t.Fatal(a)
		}
	}
}

// Use a synthetic SMTP conversation over a pipe. No listener, DNS, real
// credentials or remote recipients are involved.
func TestSMTPAcknowledgement(t *testing.T) {
	for _, reply := range []bool{true, false} {
		client, server := net.Pipe()
		deadline := time.Now().Add(4 * time.Second)
		_ = client.SetDeadline(deadline)
		_ = server.SetDeadline(deadline)
		transcript := make(chan string, 1)
		go func() {
			defer server.Close()
			reader := bufio.NewReader(server)
			var data strings.Builder
			defer func() { transcript <- data.String() }()
			_, _ = fmt.Fprint(server, "220 localhost test\r\n")
			for {
				line, e := reader.ReadString('\n')
				if e != nil {
					return
				}
				switch {
				case strings.HasPrefix(line, "EHLO "):
					_, _ = fmt.Fprint(server, "250-localhost\r\n250 AUTH PLAIN\r\n")
				case strings.HasPrefix(line, "AUTH PLAIN"):
					_, _ = fmt.Fprint(server, "235 accepted\r\n")
				case strings.HasPrefix(line, "MAIL FROM:"), strings.HasPrefix(line, "RCPT TO:"):
					data.WriteString(line)
					_, _ = fmt.Fprint(server, "250 accepted\r\n")
				case strings.HasPrefix(line, "DATA"):
					_, _ = fmt.Fprint(server, "354 ready\r\n")
					for {
						l, e := reader.ReadString('\n')
						if e != nil {
							return
						}
						if l == ".\r\n" {
							break
						}
						data.WriteString(l)
					}
					if reply {
						_, _ = fmt.Fprint(server, "250 queued\r\n")
					}
					return
				default:
					return
				}
			}
		}()
		c, e := smtp.NewClient(client, "localhost")
		if e != nil {
			t.Fatal(e)
		}
		from, to := "applicant@example.test", "jobs@example.test"
		i := &Item{Recipient: to, Subject: "Application", Body: "Synthetic introduction"}
		pdf := []byte("%PDF-1.4 synthetic")
		raw, e := message(from, i, pdf, time.Now())
		if e != nil {
			t.Fatal(e)
		}
		got := transmit(c, smtp.PlainAuth("", from, "synthetic", "localhost"), from, to, raw)
		c.Close()
		data := <-transcript
		if reply && got != accepted || !reply && got != unknown || strings.Count(data, "RCPT TO:") != 1 || !strings.Contains(data, "RCPT TO:<jobs@example.test>") || !strings.Contains(data, base64.StdEncoding.EncodeToString(pdf)) || strings.Contains(data, "Bcc:") {
			t.Fatalf("unexpected SMTP outcome %d", got)
		}
		i.Subject = "Subject\r\nBcc: other@example.test"
		if _, e = message(from, i, pdf, time.Now()); e == nil {
			t.Fatal("header injection accepted")
		}
	}
}
