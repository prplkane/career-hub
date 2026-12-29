package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestBrowserFlagsRejectCrossCommandAndUnconfirmedWrites(t *testing.T) {
	for _, args := range [][]string{
		{"browser-queue", "--stdin"}, {"browser-queue", "--offset=-1"},
		{"browser-start", "--include-email", "--stdin"}, {"browser-start", "--source-url", "https://example.test"},
		{"browser-form", "--job-id", "one", "--stdin"}, {"browser-form", "--confirm-remember", "--stdin"},
		{"remember-answer", "--stdin"}, {"remember-answer", "--stdin", "--confirm-remember=false"},
		{"remember-answer", "--confirm-remember", "--payload-file", "private"},
		{"analyze", "--include-email"}, {"record-submission", "--confirm-remember"},
		{"save-draft", "--offset=0", "--stdin"},
	} {
		var output, diagnostic bytes.Buffer
		args = append(args, "--server", "http://127.0.0.1:1")
		status := run(args, strings.NewReader(`{"question":"Sample?","answer":"private"}`), &output, &diagnostic)
		if status == 0 || diagnostic.Len() != 0 || strings.Contains(output.String(), "private") || !strings.Contains(output.String(), "AGENT_MATERIAL_ARGUMENTS_INVALID") {
			t.Fatalf("unexpected flag handling for %s", args[0])
		}
	}
}
