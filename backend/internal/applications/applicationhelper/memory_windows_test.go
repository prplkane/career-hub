package applicationhelper

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"careerhub.local/backend/internal/storage/runtimepaths"
)

func TestExplicitAnswerMemoryLifecycle(t *testing.T) {
	// Windows holds the Data Home lock for the life of the process.
	if os.Getenv("CAREERHUB_MEMORY_CHILD") != "1" {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestExplicitAnswerMemoryLifecycle$")
		cmd.Env = append(os.Environ(), "CAREERHUB_MEMORY_CHILD=1")
		raw, _ := json.Marshal(fixture(t, oracleCase{}))
		cmd.Stdin = strings.NewReader(string(raw))
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("memory fixture: %v %.1200s", e, out)
		}
		return
	}
	var root string
	if e := json.NewDecoder(os.Stdin).Decode(&root); e != nil {
		t.Fatal(e)
	}
	owner, e := runtimepaths.Open(root)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close()
	if e := owner.ClaimForProcess(); e != nil {
		t.Fatal(e)
	}
	run := func(op string, fields map[string]any, want string) *Outcome {
		t.Helper()
		// Each operation reopens the same local store.
		result, e := New(root).Run(t.Context(), Request{Operation: "answers." + op, Fields: fields})
		code := ""
		if e != nil {
			code = e.Code
		}
		if code != want {
			t.Fatalf("%s code %q, want %q", op, code, want)
		}
		if e != nil && (result.Committed || len(result.Result) != 0) {
			t.Fatal("failed request exposed data or changed the bank")
		}
		return result
	}
	read := func() (string, []answer) {
		t.Helper()
		out := run("load", nil, "")
		var b struct {
			Revision string
			Answers  []answer
		}
		if json.Unmarshal(out.Result, &b) != nil || b.Revision == "" {
			t.Fatal("invalid answer bank")
		}
		return b.Revision, b.Answers
	}
	question := "Which shift do you prefer?"
	pair := func(q, v string) map[string]any { return map[string]any{"question": q, "value": v} }
	entry := pair(question, "Evenings")
	first := run("remember", entry, "")
	if !first.Committed || string(first.Result) != `{"remembered":true}` {
		t.Fatalf("expected small receipt, committed=%t", first.Committed)
	}
	before, items := read()
	if len(items) != 1 || items[0].Question != question || items[0].Value != "Evenings" {
		t.Fatal("pair not preserved")
	}
	id := items[0].ID
	same := run("remember", pair("Which shift do you prefer? *", "Evenings"), "")
	if same.Committed || string(same.Result) != `{"remembered":false}` {
		t.Fatal("idempotent request mutated bank")
	}
	run("remember", pair(question, "Nights"), "APPLICATION_ANSWER_REVISION_CONFLICT")
	for _, input := range []map[string]any{
		pair("What is your current salary?", "100"), pair("Enter a verification code", "123"),
		pair("Do you give consent?", "Yes"), pair(question, "Multiple\nlines"),
		pair("Preferred tool?", "person@example.test"), pair("Preferred tool?", "https://example.test/secret"),
		{"question": question, "value": true},
	} {
		run("remember", input, "APPLICATION_ANSWER_INVALID")
	}
	if rev, _ := read(); rev != before {
		t.Fatal("rejected writes changed the revision")
	}
	second := "How did you hear about us?"
	run("remember", pair(second, "Newsletter"), "")
	after, _ := read()
	edit := map[string]any{"answer_id": id, "expected_revision": before, "question": second, "value_kind": "text", "value": "Mornings"}
	run("edit", edit, "APPLICATION_ANSWER_REVISION_CONFLICT")
	edit["expected_revision"] = after
	run("edit", edit, "APPLICATION_ANSWER_INVALID")
	edit["question"] = "Preferred shift?"
	run("edit", edit, "")
	rev, items := read()
	if len(items) != 2 || items[1].ID != id || items[1].Question != "Preferred shift?" || items[1].Value != "Mornings" {
		t.Fatal("edit changed wrong answer")
	}
	run("delete", map[string]any{"expected_revision": after, "answer_id": id}, "APPLICATION_ANSWER_REVISION_CONFLICT")
	run("delete", map[string]any{"expected_revision": rev, "answer_id": id}, "")
	if _, items = read(); len(items) != 1 || items[0].Question != second {
		t.Fatal("forget left wrong answers")
	}
}
