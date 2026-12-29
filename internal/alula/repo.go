package alula

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

type Repo struct{ Dir string }

func NewRepo(dir string) *Repo { return &Repo{Dir: dir} }

func (r *Repo) git(args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = r.Dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

func (r *Repo) Init() error {
	if _, err := r.git("rev-parse", "--git-dir"); err != nil {
		return errors.New("not a Git repository")
	}
	displayRefs, _ := r.git("config", "--local", "--get-all", "notes.displayRef")
	if !lineExists(displayRefs, NotesRef) {
		if _, err := r.git("config", "--local", "--add", "notes.displayRef", NotesRef); err != nil {
			return err
		}
	}
	if _, err := r.git("remote", "get-url", "origin"); err == nil {
		fetchSpec := "+" + NotesRef + ":" + NotesRef
		fetches, _ := r.git("config", "--local", "--get-all", "remote.origin.fetch")
		if !lineExists(fetches, fetchSpec) {
			if _, err := r.git("config", "--local", "--add", "remote.origin.fetch", fetchSpec); err != nil {
				return err
			}
		}
	}
	fmt.Println("Configured git alula notes display and fetch for this repository.")
	return nil
}

func lineExists(lines, want string) bool {
	for _, line := range strings.Split(lines, "\n") {
		if line == want {
			return true
		}
	}
	return false
}

func validStatus(s string) bool {
	switch s {
	case "passed", "failed", "cancelled", "running", "queued":
		return true
	}
	return false
}

func (r *Repo) Publish(rev string, result Result, signKey string) (string, error) {
	sha, err := r.git("rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return "", err
	}
	if !validStatus(result.Status) {
		return "", fmt.Errorf("invalid status %q", result.Status)
	}
	for _, j := range result.Jobs {
		if !validStatus(j.Status) {
			return "", fmt.Errorf("invalid status %q for job %q", j.Status, j.Name)
		}
	}
	result.Schema, result.Commit = Schema, sha
	result.RecordedAt = time.Now().UTC()
	result.Signature = nil

	if signKey != "" {
		sig, err := signResult(result, signKey)
		if err != nil {
			return "", fmt.Errorf("sign result: %w", err)
		}
		result.Signature = sig
	}

	b, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", err
	}
	cmd := exec.Command("git", "notes", "--ref="+NotesRef, "add", "-f", "-F", "-", sha)
	cmd.Dir, cmd.Stdin = r.Dir, bytes.NewReader(b)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("write CI note: %s", strings.TrimSpace(stderr.String()))
	}
	return sha, nil
}

func canonicalResultBytes(result Result) ([]byte, error) {
	copy := result
	copy.Signature = nil
	return json.Marshal(copy)
}

func signResult(result Result, keyPath string) (*Signature, error) {
	keyData, err := os.ReadFile(keyPath)
	if err != nil {
		return nil, fmt.Errorf("read key: %w", err)
	}

	signer, err := ssh.ParsePrivateKey(keyData)
	if err != nil {
		return nil, fmt.Errorf("parse key: %w", err)
	}

	data, err := canonicalResultBytes(result)
	if err != nil {
		return nil, err
	}

	var sigBytes []byte
	switch k := signer.(type) {
	case ssh.Signer:
		sig, err := k.Sign(rand.Reader, data)
		if err != nil {
			return nil, fmt.Errorf("sign: %w", err)
		}
		sigBytes = sig.Blob
	default:
		return nil, fmt.Errorf("unsupported key type: %T", signer)
	}

	pubKeyMarshal := signer.PublicKey().Marshal()
	sum := sha256.Sum256(pubKeyMarshal)
	sig := &Signature{
		KeyID:     base64.RawURLEncoding.EncodeToString(sum[:])[:16],
		Algorithm: signer.PublicKey().Type(),
		Value:     base64.StdEncoding.EncodeToString(sigBytes),
	}
	return sig, nil
}

func verifyResult(result Result, trustedPubKeyPath string) error {
	if result.Signature == nil {
		return errors.New("no signature present")
	}
	if result.Schema != SupportedSchema {
		return fmt.Errorf("unsupported schema %q", result.Schema)
	}

	trustedKeyData, err := os.ReadFile(trustedPubKeyPath)
	if err != nil {
		return fmt.Errorf("read trusted public key: %w", err)
	}

	pubKey, _, _, _, err := ssh.ParseAuthorizedKey(trustedKeyData)
	if err != nil {
		return fmt.Errorf("parse trusted public key: %w", err)
	}

	trustedKeyMarshal := pubKey.Marshal()
	trustedSum := sha256.Sum256(trustedKeyMarshal)
	trustedKeyID := base64.RawURLEncoding.EncodeToString(trustedSum[:])[:16]

	if trustedKeyID != result.Signature.KeyID {
		return fmt.Errorf("key ID mismatch: note has %q, trusted key has %q", result.Signature.KeyID, trustedKeyID)
	}

	data, err := canonicalResultBytes(result)
	if err != nil {
		return err
	}

	sigBytes, err := base64.StdEncoding.DecodeString(result.Signature.Value)
	if err != nil {
		return fmt.Errorf("decode signature: %w", err)
	}

	sig := &ssh.Signature{
		Format: result.Signature.Algorithm,
		Blob:   sigBytes,
	}

	if err := pubKey.Verify(data, sig); err != nil {
		return fmt.Errorf("signature verification failed: %w", err)
	}
	return nil
}

func ReadResult(path string) (Result, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Result{}, err
	}
	var result Result
	if err := json.Unmarshal(b, &result); err != nil {
		return Result{}, fmt.Errorf("decode %s: %w", path, err)
	}
	if result.Schema != "" && result.Schema != SupportedSchema {
		return Result{}, fmt.Errorf("unsupported schema %q (expected %s)", result.Schema, SupportedSchema)
	}
	return result, nil
}

func (r *Repo) result(sha string) (*Result, error) {
	out, err := r.git("notes", "--ref="+NotesRef, "show", sha)
	if err != nil {
		if strings.Contains(err.Error(), "no note found") {
			return nil, nil
		}
		return nil, err
	}
	var result Result
	if err := json.Unmarshal([]byte(out), &result); err != nil {
		return nil, fmt.Errorf("invalid CI note on %s: %w", Short(sha), err)
	}
	if result.Schema != "" && result.Schema != SupportedSchema {
		return nil, fmt.Errorf("unsupported schema %q on %s", result.Schema, Short(sha))
	}
	if result.Commit != sha {
		return nil, fmt.Errorf("note commit %s does not match requested commit %s", result.Commit, sha)
	}
	return &result, nil
}

func (r *Repo) Status(rev string, verify bool, trustedPubKeyPath string) (Status, error) {
	sha, err := r.git("rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return Status{}, err
	}
	subject, err := r.git("show", "-s", "--format=%s", sha)
	if err != nil {
		return Status{}, err
	}
	branch, _ := r.git("rev-parse", "--symbolic-full-name", rev)
	branch = strings.TrimPrefix(branch, "refs/heads/")
	if strings.HasPrefix(branch, "refs/") || branch == sha {
		branch = ""
	}
	ci, err := r.result(sha)
	if err != nil {
		return Status{}, err
	}
	if verify && ci != nil {
		if trustedPubKeyPath == "" {
			return Status{}, errors.New("verification requires --public-key-file")
		}
		if err := verifyResult(*ci, trustedPubKeyPath); err != nil {
			return Status{}, fmt.Errorf("verification failed: %w", err)
		}
	}
	envs, err := r.Environments()
	if err != nil {
		return Status{}, err
	}
	return Status{Commit: sha, Subject: subject, Branch: branch, CI: ci, Environments: envs}, nil
}

func envRef(name string) (string, error) {
	if name == "" || strings.ContainsAny(name, " ~^:?*[\\") || strings.Contains(name, "..") || strings.HasPrefix(name, ".") {
		return "", fmt.Errorf("invalid environment name %q", name)
	}
	return "refs/alula/environments/" + name, nil
}

func (r *Repo) Environments() ([]Environment, error) {
	out, err := r.git("for-each-ref", "--format=%(refname:strip=3) %(objectname)", "refs/alula/environments/")
	if err != nil {
		return nil, err
	}
	var envs []Environment
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			envs = append(envs, Environment{Name: fields[0], Commit: fields[1]})
		}
	}
	sort.Slice(envs, func(i, j int) bool { return envs[i].Name < envs[j].Name })
	return envs, nil
}

func (r *Repo) Promote(rev, environment string, force bool) (string, error) {
	ref, err := envRef(environment)
	if err != nil {
		return "", err
	}
	sha, err := r.git("rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return "", err
	}
	if !force {
		result, err := r.result(sha)
		if err != nil {
			return "", err
		}
		if result == nil || result.Status != "passed" {
			return "", errors.New("promotion requires a passing CI note (use --force to override)")
		}
	}
	if _, err := r.git("update-ref", ref, sha); err != nil {
		return "", err
	}
	return sha, nil
}

func (r *Repo) PushNotes(remote string) error {
	if _, err := r.git("remote", "get-url", remote); err != nil {
		return fmt.Errorf("remote %q not found", remote)
	}
	_, err := r.git("push", remote, NotesRef+":"+NotesRef)
	return err
}

func (r *Repo) PushEnvironment(remote, environment string) error {
	if _, err := r.git("remote", "get-url", remote); err != nil {
		return fmt.Errorf("remote %q not found", remote)
	}
	ref, err := envRef(environment)
	if err != nil {
		return err
	}
	_, err = r.git("push", remote, ref+":"+ref)
	return err
}

func PrintJSON(w io.Writer, value any) error { return json.NewEncoder(w).Encode(value) }

func Short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

func Render(s Status) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Commit %s  %s\n", Short(s.Commit), s.Subject)
	if s.Branch != "" {
		fmt.Fprintf(&b, "Branch %s\n", s.Branch)
	}
	b.WriteString("\nCI\n")
	if s.CI == nil {
		b.WriteString("  ○ no result recorded\n")
	} else {
		sigStatus := ""
		if s.CI.Signature != nil {
			sigStatus = " [signed]"
		}
		fmt.Fprintf(&b, "  %s %s%s", icon(s.CI.Status), strings.ToUpper(s.CI.Status), sigStatus)
		if s.CI.Provider != "" {
			fmt.Fprintf(&b, " (%s", s.CI.Provider)
			if s.CI.RunID != "" {
				fmt.Fprintf(&b, "/%s", s.CI.RunID)
			}
			b.WriteString(")")
		}
		b.WriteByte('\n')
		for _, j := range s.CI.Jobs {
			fmt.Fprintf(&b, "  %s %-24s %s\n", icon(j.Status), j.Name, j.Status)
		}
		for _, a := range s.CI.Artifacts {
			fmt.Fprintf(&b, "    artifact: %s\n", a)
		}
	}
	b.WriteString("\nEnvironments\n")
	if len(s.Environments) == 0 {
		b.WriteString("  ○ none\n")
	}
	for _, e := range s.Environments {
		marker := " "
		if e.Commit == s.Commit {
			marker = "●"
		}
		fmt.Fprintf(&b, "  %s %-16s %s\n", marker, e.Name, Short(e.Commit))
	}
	return b.String()
}

func icon(status string) string {
	switch status {
	case "passed":
		return "✓"
	case "failed", "cancelled":
		return "✗"
	case "running":
		return "●"
	default:
		return "○"
	}
}

func (r *Repo) Watch(ctx context.Context, rev string, interval time.Duration, jsonl bool, w io.Writer) error {
	if interval <= 0 {
		return errors.New("interval must be positive")
	}
	var last string
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		s, err := r.Status(rev, false, "")
		if err != nil {
			return err
		}
		b, _ := json.Marshal(s)
		sum := sha256.Sum256(b)
		fingerprint := hex.EncodeToString(sum[:])
		if fingerprint != last {
			if jsonl {
				if err := PrintJSON(w, s); err != nil {
					return err
				}
			} else {
				if last != "" {
					fmt.Fprint(w, "\033[2J\033[H")
				}
				fmt.Fprint(w, Render(s))
			}
			last = fingerprint
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
