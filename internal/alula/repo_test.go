package alula

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func testRepo(t *testing.T) *Repo {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.com")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "README.md")
	run("commit", "-qm", "initial")
	run("remote", "add", "origin", "file:///dev/null")
	return NewRepo(dir)
}

func generateTestKey(t *testing.T) (string, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	privBlock := &pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}
	privData := pem.EncodeToMemory(privBlock)
	privFile := filepath.Join(t.TempDir(), "test_key")
	if err := os.WriteFile(privFile, privData, 0o600); err != nil {
		t.Fatal(err)
	}

	sshPubKey, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	authKey := ssh.MarshalAuthorizedKey(sshPubKey)
	pubFile := filepath.Join(t.TempDir(), "test_key.pub")
	if err := os.WriteFile(pubFile, authKey, 0o644); err != nil {
		t.Fatal(err)
	}
	return privFile, pubFile
}

func TestPublishStatusAndPromote(t *testing.T) {
	r := testRepo(t)
	sha, err := r.Publish("HEAD", Result{Status: "passed", Provider: "test", Jobs: []Job{{Name: "unit", Status: "passed"}}}, "")
	if err != nil {
		t.Fatal(err)
	}
	s, err := r.Status("HEAD", false, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.CI == nil || s.CI.Commit != sha || s.CI.Status != "passed" {
		t.Fatalf("unexpected status: %#v", s)
	}
	if _, err := r.Promote("HEAD", "staging", false); err != nil {
		t.Fatal(err)
	}
	envs, err := r.Environments()
	if err != nil {
		t.Fatal(err)
	}
	if len(envs) != 1 || envs[0].Name != "staging" || envs[0].Commit != sha {
		t.Fatalf("unexpected envs: %#v", envs)
	}
	if rendered := Render(s); !strings.Contains(rendered, "PASSED") {
		t.Fatalf("render missing status: %s", rendered)
	}
}

func TestPromotionRequiresPassingCI(t *testing.T) {
	r := testRepo(t)
	if _, err := r.Promote("HEAD", "production", false); err == nil {
		t.Fatal("expected promotion to fail")
	}
	if _, err := r.Promote("HEAD", "production", true); err != nil {
		t.Fatal(err)
	}
}

func TestRejectsInvalidStatusAndEnvironment(t *testing.T) {
	r := testRepo(t)
	if _, err := r.Publish("HEAD", Result{Status: "great"}, ""); err == nil {
		t.Fatal("expected invalid status error")
	}
	if _, err := r.Promote("HEAD", "../prod", true); err == nil {
		t.Fatal("expected invalid environment error")
	}
}

func TestInitIsIdempotent(t *testing.T) {
	r := testRepo(t)
	if err := r.Init(); err != nil {
		t.Fatal(err)
	}
	if err := r.Init(); err != nil {
		t.Fatal(err)
	}
	out, err := r.git("config", "--get-all", "notes.displayRef")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(out, NotesRef); got != 1 {
		t.Fatalf("expected one display ref, got %d: %q", got, out)
	}
	promoOut, err := r.git("config", "--get-all", "remote.origin.fetch")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(promoOut, NotesRef) {
		t.Fatalf("expected notes fetch ref, got %q", promoOut)
	}
}

func TestPublishWithSigning(t *testing.T) {
	r := testRepo(t)
	keyFile, _ := generateTestKey(t)

	_, err := r.Publish("HEAD", Result{Status: "passed", Provider: "test", Jobs: []Job{{Name: "unit", Status: "passed"}}}, keyFile)
	if err != nil {
		t.Fatal(err)
	}

	s, err := r.Status("HEAD", false, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.CI == nil || s.CI.Signature == nil {
		t.Fatal("expected signed result")
	}
	if s.CI.Signature.KeyID == "" || s.CI.Signature.Algorithm == "" || s.CI.Signature.Value == "" {
		t.Fatal("signature missing fields")
	}
}

func TestReadResultValidatesSchema(t *testing.T) {
	tmpDir := t.TempDir()
	badSchema := filepath.Join(tmpDir, "bad.json")
	if err := os.WriteFile(badSchema, []byte(`{"schema": "https://example.com/other", "status": "passed"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadResult(badSchema); err == nil {
		t.Fatal("expected schema validation error")
	}

	goodSchema := filepath.Join(tmpDir, "good.json")
	if err := os.WriteFile(goodSchema, []byte(`{"schema": "`+SupportedSchema+`", "status": "passed"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := ReadResult(goodSchema)
	if err != nil {
		t.Fatal(err)
	}
	if result.Schema != SupportedSchema {
		t.Fatalf("expected schema %s, got %s", SupportedSchema, result.Schema)
	}
}

func TestPushNotesValidatesRemote(t *testing.T) {
	r := testRepo(t)
	err := r.PushNotes("nonexistent")
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("expected remote not found error, got: %v", err)
	}
}

func TestResultResultUnmarshalHandlesMissingFields(t *testing.T) {
	r := testRepo(t)
	sha, err := r.Publish("HEAD", Result{Status: "passed", Provider: "test", Jobs: []Job{{Name: "unit", Status: "passed"}}}, "")
	if err != nil {
		t.Fatal(err)
	}

	noteOut, err := r.git("notes", "--ref="+NotesRef, "show", sha)
	if err != nil {
		t.Fatal(err)
	}

	var result Result
	if err := json.Unmarshal([]byte(noteOut), &result); err != nil {
		t.Fatal(err)
	}
	if result.Schema != Schema {
		t.Fatalf("schema not set: %s", result.Schema)
	}
	if result.Commit != sha {
		t.Fatalf("commit not set: %s", result.Commit)
	}
	if result.RecordedAt.IsZero() {
		t.Fatal("recorded_at not set")
	}
}

func TestWatchDetectsChanges(t *testing.T) {
	r := testRepo(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	changes := make(chan string, 2)
	go func() {
		time.Sleep(100 * time.Millisecond)
		r.Publish("HEAD", Result{Status: "running", Provider: "test"}, "")
		changes <- "running"
		time.Sleep(100 * time.Millisecond)
		r.Publish("HEAD", Result{Status: "passed", Provider: "test", Jobs: []Job{{Name: "unit", Status: "passed"}}}, "")
		changes <- "passed"
	}()

	var statuses []string
	err := r.Watch(ctx, "HEAD", 50*time.Millisecond, true, &testWriter{changes: &statuses})
	if err != nil && !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if len(statuses) < 2 {
		t.Fatalf("expected at least 2 status updates, got %d: %v", len(statuses), statuses)
	}
}

type testWriter struct {
	changes *[]string
}

func (w *testWriter) Write(p []byte) (n int, err error) {
	var s Status
	if json.Unmarshal(p, &s) == nil {
		if s.CI != nil {
			*w.changes = append(*w.changes, s.CI.Status)
		}
	}
	return len(p), nil
}

func TestEnvRefValidation(t *testing.T) {
	tests := []struct {
		name    string
		wantErr bool
	}{
		{"valid", false},
		{"", true},
		{"../prod", true},
		{"prod..", true},
		{".hidden", true},
		{"with space", true},
		{"with~tilde", true},
		{"with^caret", true},
		{"with:colon", true},
		{"with?question", true},
		{"with*star", true},
		{"with[bracket", true},
		{"with\\backslash", true},
	}
	for _, tc := range tests {
		_, err := envRef(tc.name)
		if (err != nil) != tc.wantErr {
			t.Errorf("envRef(%q): wantErr=%v, got err=%v", tc.name, tc.wantErr, err)
		}
	}
}

func TestValidStatus(t *testing.T) {
	valid := []string{"passed", "failed", "cancelled", "running", "queued"}
	invalid := []string{"great", "success", "error", "pending", ""}
	for _, s := range valid {
		if !validStatus(s) {
			t.Errorf("validStatus(%q) = false, want true", s)
		}
	}
	for _, s := range invalid {
		if validStatus(s) {
			t.Errorf("validStatus(%q) = true, want false", s)
		}
	}
}

func TestCanonicalResultBytesExcludesSignature(t *testing.T) {
	keyFile, _ := generateTestKey(t)
	r := testRepo(t)
	sha, err := r.Publish("HEAD", Result{Status: "passed", Provider: "test"}, keyFile)
	if err != nil {
		t.Fatal(err)
	}

	s, err := r.Status("HEAD", false, "")
	if err != nil {
		t.Fatal(err)
	}

	if s.CI.Signature == nil {
		t.Fatal("expected signature")
	}

	canonical, err := canonicalResultBytes(*s.CI)
	if err != nil {
		t.Fatal(err)
	}

	var canonicalResult Result
	if err := json.Unmarshal(canonical, &canonicalResult); err != nil {
		t.Fatal(err)
	}
	if canonicalResult.Signature != nil {
		t.Fatal("canonical bytes should not include signature")
	}
	if canonicalResult.Schema != Schema || canonicalResult.Commit != sha {
		t.Fatal("canonical bytes missing required fields")
	}
}

func TestStatusVerifyFailsWithoutSignature(t *testing.T) {
	r := testRepo(t)
	r.Publish("HEAD", Result{Status: "passed", Provider: "test"}, "")

	_, err := r.Status("HEAD", true, "")
	if err == nil {
		t.Fatal("expected verification error without signature")
	}
	if !strings.Contains(err.Error(), "verification requires") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestReadResultRejectsInvalidJSON(t *testing.T) {
	tmpDir := t.TempDir()
	badFile := filepath.Join(tmpDir, "bad.json")
	if err := os.WriteFile(badFile, []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadResult(badFile); err == nil {
		t.Fatal("expected JSON decode error")
	}
}

func TestStatusVerifyValidSignature(t *testing.T) {
	r := testRepo(t)
	privFile, pubFile := generateTestKey(t)

	_, err := r.Publish("HEAD", Result{Status: "passed", Provider: "test", Jobs: []Job{{Name: "unit", Status: "passed"}}}, privFile)
	if err != nil {
		t.Fatal(err)
	}

	s, err := r.Status("HEAD", true, pubFile)
	if err != nil {
		t.Fatalf("verification failed unexpectedly: %v", err)
	}
	if s.CI == nil || s.CI.Signature == nil {
		t.Fatal("expected signed result")
	}
}

func TestStatusVerifyTamperedResult(t *testing.T) {
	r := testRepo(t)
	privFile, pubFile := generateTestKey(t)

	sha, err := r.Publish("HEAD", Result{Status: "passed", Provider: "test", Jobs: []Job{{Name: "unit", Status: "passed"}}}, privFile)
	if err != nil {
		t.Fatal(err)
	}

	noteOut, err := r.git("notes", "--ref="+NotesRef, "show", sha)
	if err != nil {
		t.Fatal(err)
	}

	var tampered Result
	if err := json.Unmarshal([]byte(noteOut), &tampered); err != nil {
		t.Fatal(err)
	}
	tampered.Status = "failed"

	tamperedBytes, err := json.MarshalIndent(tampered, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "notes", "--ref="+NotesRef, "add", "-f", "-F", "-", sha)
	cmd.Dir, cmd.Stdin = r.Dir, bytes.NewReader(tamperedBytes)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("write tampered note: %s", strings.TrimSpace(stderr.String()))
	}

	_, err = r.Status("HEAD", true, pubFile)
	if err == nil {
		t.Fatal("expected verification failure for tampered result")
	}
	if !strings.Contains(err.Error(), "signature verification failed") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStatusVerifyWrongKey(t *testing.T) {
	r := testRepo(t)
	privFile, _ := generateTestKey(t)
	_, otherPubFile := generateTestKey(t)

	_, err := r.Publish("HEAD", Result{Status: "passed", Provider: "test", Jobs: []Job{{Name: "unit", Status: "passed"}}}, privFile)
	if err != nil {
		t.Fatal(err)
	}

	_, err = r.Status("HEAD", true, otherPubFile)
	if err == nil {
		t.Fatal("expected verification failure for wrong key")
	}
	if !strings.Contains(err.Error(), "key ID mismatch") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestStatusVerifyUnsignedResult(t *testing.T) {
	r := testRepo(t)
	_, pubFile := generateTestKey(t)

	r.Publish("HEAD", Result{Status: "passed", Provider: "test"}, "")

	_, err := r.Status("HEAD", true, pubFile)
	if err == nil {
		t.Fatal("expected verification failure for unsigned result")
	}
	if !strings.Contains(err.Error(), "no signature present") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPromoteForceBypassesCICheck(t *testing.T) {
	r := testRepo(t)
	sha, err := r.Promote("HEAD", "prod", true)
	if err != nil {
		t.Fatal(err)
	}
	if sha == "" {
		t.Fatal("expected commit SHA")
	}
	envs, err := r.Environments()
	if err != nil {
		t.Fatal(err)
	}
	if len(envs) != 1 || envs[0].Name != "prod" {
		t.Fatalf("unexpected envs: %#v", envs)
	}
}

func TestResultRejectsNoteForWrongCommit(t *testing.T) {
	r := testRepo(t)

	shaA, err := r.Publish("HEAD", Result{Status: "passed", Provider: "test", Jobs: []Job{{Name: "unit", Status: "passed"}}}, "")
	if err != nil {
		t.Fatal(err)
	}

	r.git("commit", "--allow-empty", "-qm", "second")
	shaB, err := r.git("rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	noteOut, err := r.git("notes", "--ref="+NotesRef, "show", shaA)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", "notes", "--ref="+NotesRef, "add", "-f", "-F", "-", shaB)
	cmd.Dir, cmd.Stdin = r.Dir, bytes.NewReader([]byte(noteOut))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("copy note: %s", strings.TrimSpace(stderr.String()))
	}

	_, err = r.result(shaB)
	if err == nil {
		t.Fatal("expected error for note with mismatched commit")
	}
	if !strings.Contains(err.Error(), "note commit") || !strings.Contains(err.Error(), shaA[:8]) {
		t.Fatalf("unexpected error: %v", err)
	}

	_, err = r.Status(shaB, false, "")
	if err == nil {
		t.Fatal("expected Status to fail for note with mismatched commit")
	}
	if !strings.Contains(err.Error(), "note commit") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestPublishWithFileClearsSignature(t *testing.T) {
	r := testRepo(t)
	privFile, _ := generateTestKey(t)

	shaA, err := r.Publish("HEAD", Result{Status: "passed", Provider: "test", Jobs: []Job{{Name: "unit", Status: "passed"}}}, privFile)
	if err != nil {
		t.Fatal(err)
	}

	s, err := r.Status("HEAD", false, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.CI == nil || s.CI.Signature == nil {
		t.Fatal("expected signed result")
	}

	r.git("commit", "--allow-empty", "-qm", "second")

	tmpFile := filepath.Join(t.TempDir(), "result.json")
	noteOut, err := r.git("notes", "--ref="+NotesRef, "show", shaA)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tmpFile, []byte(noteOut), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := ReadResult(tmpFile)
	if err != nil {
		t.Fatal(err)
	}
	shaB, err := r.Publish("HEAD", loaded, "")
	if err != nil {
		t.Fatal(err)
	}

	s, err = r.Status("HEAD", false, "")
	if err != nil {
		t.Fatal(err)
	}
	if s.CI == nil {
		t.Fatal("expected CI result")
	}
	if s.CI.Signature != nil {
		t.Fatalf("expected signature to be cleared when publishing from file, got %#v", s.CI.Signature)
	}
	if s.CI.Commit != shaB {
		t.Fatalf("expected commit %s, got %s", shaB, s.CI.Commit)
	}
	if s.CI.Status != "passed" {
		t.Fatalf("expected status passed, got %s", s.CI.Status)
	}
}
