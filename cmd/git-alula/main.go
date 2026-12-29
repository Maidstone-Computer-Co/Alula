package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"syscall"
	"time"

	"github.com/Maidstone-Computer-Co/alula/internal/alula"
)

func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "alula:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		usage()
		return nil
	}
	repo := alula.NewRepo("")
	switch args[0] {
	case "help", "-h", "--help":
		usage()
		return nil
	case "version", "--version":
		fmt.Println(version())
		return nil
	case "init":
		return repo.Init()
	case "publish":
		return publish(repo, args[1:])
	case "status":
		return status(repo, args[1:])
	case "watch":
		return watch(repo, args[1:])
	case "env":
		return env(repo, args[1:])
	case "promote":
		return promote(repo, args[1:])
	default:
		return fmt.Errorf("unknown command %q (run git alula help)", args[0])
	}
}

func usage() {
	fmt.Print(`Alula records CI results and deployment intent in Git.

Usage:
  git alula init
  git alula publish [--commit REV] [--status STATUS] [--job NAME=STATUS] [--artifact URI] [--sign KEY]
  git alula publish --file result.json [--push REMOTE] [--sign KEY]
  git alula status [--json] [--verify] [--public-key-file PATH] [REV]
  git alula watch [--interval DURATION] [--jsonl] [REV]
  git alula env [NAME]
  git alula promote [--push REMOTE] [--force] REV ENV
`)
}

type jobsFlag []alula.Job

func (j *jobsFlag) String() string { return fmt.Sprint(*j) }
func (j *jobsFlag) Set(value string) error {
	name, status, ok := strings.Cut(value, "=")
	if !ok || name == "" || status == "" {
		return errors.New("job must be NAME=STATUS")
	}
	*j = append(*j, alula.Job{Name: name, Status: status})
	return nil
}

func publish(repo *alula.Repo, args []string) error {
	fs := flag.NewFlagSet("publish", flag.ContinueOnError)
	commit := fs.String("commit", "HEAD", "commit to annotate")
	resultStatus := fs.String("status", "", "passed, failed, cancelled, or running")
	provider := fs.String("provider", os.Getenv("CI_PROVIDER"), "CI provider")
	runID := fs.String("run-id", os.Getenv("CI_RUN_ID"), "provider run ID")
	artifact := fs.String("artifact", "", "immutable artifact URI")
	file := fs.String("file", "", "JSON result file")
	push := fs.String("push", "", "push notes to this remote")
	signKey := fs.String("sign", "", "SSH private key file for signing")
	var jobs jobsFlag
	fs.Var(&jobs, "job", "job result as NAME=STATUS (repeatable)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	result := alula.Result{Status: *resultStatus, Provider: *provider, RunID: *runID, Jobs: jobs}
	if *artifact != "" {
		result.Artifacts = []string{*artifact}
	}
	if *file != "" {
		loaded, err := alula.ReadResult(*file)
		if err != nil {
			return err
		}
		result = loaded
	}
	if result.Status == "" {
		return errors.New("--status or --file is required")
	}
	sha, err := repo.Publish(*commit, result, *signKey)
	if err != nil {
		return err
	}
	if *push != "" {
		if err := repo.PushNotes(*push); err != nil {
			return err
		}
	}
	fmt.Printf("Published %s CI result for %s\n", result.Status, alula.Short(sha))
	return nil
}

func status(repo *alula.Repo, args []string) error {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	jsonOutput := fs.Bool("json", false, "print machine-readable JSON")
	verify := fs.Bool("verify", false, "verify signature on CI result")
	publicKeyFile := fs.String("public-key-file", "", "trusted SSH public key file for verification")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rev := "HEAD"
	if fs.NArg() > 0 {
		rev = fs.Arg(0)
	}
	s, err := repo.Status(rev, *verify, *publicKeyFile)
	if err != nil {
		return err
	}
	if *jsonOutput {
		return alula.PrintJSON(os.Stdout, s)
	}
	fmt.Print(alula.Render(s))
	return nil
}

func watch(repo *alula.Repo, args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	interval := fs.Duration("interval", 2*time.Second, "poll interval")
	jsonl := fs.Bool("jsonl", false, "emit changed snapshots as JSON lines")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rev := "HEAD"
	if fs.NArg() > 0 {
		rev = fs.Arg(0)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return repo.Watch(ctx, rev, *interval, *jsonl, os.Stdout)
}

func env(repo *alula.Repo, args []string) error {
	envs, err := repo.Environments()
	if err != nil {
		return err
	}
	if len(args) == 1 {
		for _, e := range envs {
			if e.Name == args[0] {
				fmt.Printf("%s\t%s\n", e.Name, e.Commit)
				return nil
			}
		}
		return fmt.Errorf("environment %q not found", args[0])
	}
	for _, e := range envs {
		fmt.Printf("%-16s %s\n", e.Name, alula.Short(e.Commit))
	}
	return nil
}

func promote(repo *alula.Repo, args []string) error {
	fs := flag.NewFlagSet("promote", flag.ContinueOnError)
	push := fs.String("push", "", "push environment ref to this remote")
	force := fs.Bool("force", false, "allow promotion without passing CI evidence")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: git alula promote REV ENV")
	}
	sha, err := repo.Promote(fs.Arg(0), fs.Arg(1), *force)
	if err != nil {
		return err
	}
	if *push != "" {
		if err := repo.PushEnvironment(*push, fs.Arg(1)); err != nil {
			return err
		}
	}
	fmt.Printf("Promoted %s to %s\n", alula.Short(sha), fs.Arg(1))
	return nil
}
