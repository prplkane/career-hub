package applications

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"careerhub.local/backend/internal/storage/sqlitestore"
)

func TestResumeApplicationReferences(t *testing.T) {
	path := filepath.Join(t.TempDir(), "synthetic.db")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	db, err := sqlitestore.OpenReadWriteExisting(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE job_applications(job_id TEXT PRIMARY KEY, company TEXT, title TEXT, applied_resume_id TEXT, applied_resume_recorded INTEGER);
	CREATE TABLE application_resume_attachments(resume_id TEXT, job_id TEXT, attached_at TEXT);
	CREATE TABLE application_applied_resume_events(event_id INTEGER PRIMARY KEY, job_id TEXT, resume_id TEXT, action TEXT, occurred_at TEXT);
	INSERT INTO job_applications VALUES ('j1','Fictional','Systems Engineer','r1',1), ('j2','Another fictional company','Engineer',NULL,0), ('j3','Legacy synthetic','Engineer','r1',1);
	INSERT INTO application_resume_attachments VALUES ('r2','j1','2026-12-23'), ('r1','j2','2026-12-22');
	INSERT INTO application_applied_resume_events VALUES (1,'j1','r1','initial_snapshot','2026-12-20'), (2,'j1','r2','corrected','2026-12-21');`)
	if err != nil {
		t.Fatal(err)
	}
	refs := map[string][]ResumeApplicationReference{}
	q := &queryState{conn: db, ctx: context.Background(), budget: budget{remaining: MaxScannedBytes}}
	if problem := resumeApplicationReferences(q, []string{"r1", "r2", "unused"}, refs); problem != nil {
		t.Fatalf("read references: %v", problem)
	}
	if len(refs["r1"]) != 3 || len(refs["r2"]) != 1 || len(refs["unused"]) != 0 {
		t.Fatalf("unexpected reference counts: %#v", refs)
	}
	got := map[string]ResumeApplicationReference{}
	for _, ref := range refs["r1"] {
		got[ref.JobID] = ref
	}
	if got["j1"].Submitted || !got["j1"].Historical || got["j1"].Selected || got["j1"].LastUsedAt != "2026-12-20" {
		t.Fatalf("original snapshot should be historical: %#v", got["j1"])
	}
	if !got["j2"].Selected || got["j2"].Submitted || !got["j3"].Submitted {
		t.Fatalf("selection or legacy snapshot lost: %#v", got)
	}
	if ref := refs["r2"][0]; !ref.Selected || !ref.Submitted || ref.JobID != "j1" {
		t.Fatalf("current corrected submission: %#v", ref)
	}
	if _, err := db.Exec("INSERT INTO application_applied_resume_events VALUES (3,'j1',NULL,'corrected','2026-12-23')"); err != nil {
		t.Fatal(err)
	}
	refs = map[string][]ResumeApplicationReference{}
	if problem := resumeApplicationReferences(q, []string{"r2"}, refs); problem != nil {
		t.Fatal(problem)
	}
	if len(refs["r2"]) != 1 || refs["r2"][0].Submitted || !refs["r2"][0].Historical {
		t.Fatal("a later unknown submission must not revive a prior one")
	}
}
