// Package server provisions only fresh, adapter-owned Server state through
// the local operator channel. Shared cases never inspect Server's SQLite.
package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

type Adapter struct{}
type state struct {
	root, binary, dir string
	probe             string
	modfile           string
	process           *exec.Cmd
	log               *os.File
}

func init()                             { runner.RegisterAdapter(&Adapter{}) }
func (*Adapter) Name() string           { return "wip-server" }
func (*Adapter) Version() string        { return "1" }
func (*Adapter) Capabilities() []string { return []string{"provision"} }

func (*Adapter) Start(ctx context.Context, cfg runner.TargetConfig) (target *runner.Target, err error) {
	path, _ := cfg.AdapterConfig["server_path"].(string)
	pin, _ := cfg.AdapterConfig["expect_revision"].(string)
	if path == "" || pin == "" {
		return nil, fmt.Errorf("server_path and expect_revision required")
	}
	out, err := exec.CommandContext(ctx, "git", "-C", path, "rev-parse", "HEAD").Output()
	if err != nil {
		return nil, err
	}
	head := strings.TrimSpace(string(out))
	if head != pin {
		return nil, fmt.Errorf("Server revision %s != %s", head, pin)
	}
	s := &state{}
	defer func() {
		if err != nil {
			s.stop()
		}
	}()
	// Keep the owner-private Unix socket below sockaddr_un's path limit.
	s.root, err = os.MkdirTemp("", "ws-")
	if err != nil {
		return nil, err
	}
	s.binary, s.dir = filepath.Join(s.root, "wip-server"), filepath.Join(s.root, "state")
	args := []string{"build", "-o", s.binary}
	if enabled, _ := cfg.AdapterConfig["overlap_probe"].(bool); enabled {
		overlay, err := s.overlay(ctx, path)
		if err != nil {
			return nil, err
		}
		args = append(args, "-overlay", overlay, "-modfile", s.modfile)
	}
	build := exec.CommandContext(ctx, "go", append(args, "./cmd/wip-server")...)
	build.Dir = path
	if out, err := build.CombinedOutput(); err != nil {
		return nil, fmt.Errorf("build: %w: %s", err, out)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	origin := "http://127.0.0.1:" + strconv.Itoa(port)
	if _, err = s.run(ctx, "init", "--state-dir", s.dir, "--listen-port", strconv.Itoa(port), "--external-url", origin); err != nil {
		return nil, err
	}
	s.log, err = os.Create(filepath.Join(s.root, "server.log"))
	if err != nil {
		return nil, err
	}
	s.process = exec.CommandContext(ctx, s.binary, "serve", "--state-dir", s.dir)
	if s.probe != "" {
		s.process.Env = append(os.Environ(), "WIP_CONFORMANCE_PROBE_DIR="+s.probe)
	}
	s.process.Stdout, s.process.Stderr = s.log, s.log
	if err = s.process.Start(); err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: time.Second}
	ready := false
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		response, e := client.Get(origin + "/health")
		if e == nil {
			response.Body.Close()
			if response.StatusCode == 200 {
				ready = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		log, _ := os.ReadFile(filepath.Join(s.root, "server.log"))
		return nil, fmt.Errorf("Server readiness failed: %s", log)
	}
	raw, err := os.ReadFile(s.binary)
	if err != nil {
		return nil, err
	}
	dirty, err := exec.CommandContext(ctx, "git", "-C", path, "status", "--porcelain").Output()
	if err != nil {
		return nil, err
	}
	extras := map[string]string{}
	if s.probe != "" {
		extras["overlap_instrumentation"] = "test-only Go build overlay: handler context tagging + synchronous SQL listener + actual pool stats"
		extras["overlap_probe_sha256"] = probeHash()
	}
	return &runner.Target{Name: cfg.Name, Adapter: "wip-server", AdapterVersion: "1", Origin: origin, RunID: cfg.RunID, Private: s,
		Revision: runner.Revision{VCSRevision: head, VCSDirty: strings.Fields(string(dirty)), RevisionMatch: true,
			Runtime: map[string]string{"binary_sha256": fmt.Sprintf("%x", sha256.Sum256(raw))}, Extras: extras}}, nil
}

func (s *state) run(ctx context.Context, args ...string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, s.binary, args...).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("Server %s: %w: %s", args[0], err, out)
	}
	return out, nil
}

func (s *state) operator(ctx context.Context, args ...string) (map[string]json.RawMessage, error) {
	out, err := s.run(ctx, append([]string{"operator", "--state-dir", s.dir}, args...)...)
	if err != nil {
		return nil, err
	}
	var result struct {
		Result map[string]json.RawMessage `json:"result"`
	}
	err = json.Unmarshal(out, &result)
	return result.Result, err
}

func (*Adapter) Provision(ctx context.Context, t *runner.Target, spec runner.ScenarioSpec) (*runner.Manifest, error) {
	s := t.Private.(*state)
	if len(spec.FeedRows) != 0 || len(spec.BlobSeeds) != 0 {
		return nil, fmt.Errorf("Server adapter does not seed internals")
	}
	m := &runner.Manifest{Origin: "adapter", Accounts: map[string]runner.AccountEntry{}, Orgs: map[string]runner.OrgEntry{}, Repos: map[string]runner.RepoEntry{}}
	for _, a := range spec.Accounts {
		password := filepath.Join(s.root, "password")
		if err := os.WriteFile(password, []byte(a.Password), 0600); err != nil {
			return nil, err
		}
		name := a.Name
		if name == "" {
			name = a.Role
		}
		r, err := s.operator(ctx, "account", "create", "--name", name, "--email", a.Email, "--password-file", password)
		os.Remove(password)
		if err != nil {
			return nil, err
		}
		var user struct {
			ID int64 `json:"id"`
		}
		if err := json.Unmarshal(r["account"], &user); err != nil {
			return nil, err
		}
		r, err = s.operator(ctx, "organization", "list", "--account", a.Email)
		if err != nil {
			return nil, err
		}
		var orgs []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(r["organizations"], &orgs); err != nil {
			return nil, err
		}
		acct := runner.AccountEntry{Role: a.Role, Email: a.Email, UserID: user.ID}
		for _, org := range orgs {
			if org.Kind == "personal" {
				acct.PersonalOrgID = org.ID
			}
		}
		if acct.PersonalOrgID == "" {
			return nil, fmt.Errorf("missing personal organization")
		}
		m.Accounts[a.Role] = acct
	}
	for _, o := range spec.Orgs {
		if len(o.Members) == 0 {
			return nil, fmt.Errorf("organization needs members")
		}
		owner := o.Members[0].Account
		for _, member := range o.Members {
			if member.Role == "owner" {
				owner = member.Account
				break
			}
		}
		id := m.Accounts[owner].PersonalOrgID
		if o.Kind == "shared" {
			r, err := s.operator(ctx, "organization", "create", "--account", m.Accounts[owner].Email, "--name", "Conformance "+o.Ref, "--slug", fmt.Sprintf("conf-%x", sha256.Sum256([]byte(spec.CaseID+o.Ref))))
			if err != nil {
				return nil, err
			}
			var org struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(r["organization"], &org); err != nil {
				return nil, err
			}
			id = org.ID
		}
		members := map[string]string{}
		for _, member := range o.Members {
			members[member.Account] = member.Role
			if member.Account != owner {
				if _, err := s.operator(ctx, "member", "provision", "--account", m.Accounts[owner].Email, "--organization", id, "--member", m.Accounts[member.Account].Email, "--role", member.Role); err != nil {
					return nil, err
				}
			}
		}
		m.Orgs[o.Ref] = runner.OrgEntry{Ref: o.Ref, ID: id, Kind: o.Kind, Members: members}
	}
	for _, repo := range spec.Repos {
		entry := runner.RepoEntry{Ref: repo.Ref, Org: repo.Org, Origin: "adapter"}
		if repo.ViaAPI {
			entry.Origin = "api"
			m.Repos[repo.Ref] = entry
			continue
		}
		org, ok := m.Orgs[repo.Org]
		owner, id := repo.Org, m.Accounts[repo.Org].PersonalOrgID
		if ok {
			id = org.ID
			for account, role := range org.Members {
				if role == "owner" {
					owner = account
					break
				}
			}
		}
		slug := repo.Slug
		if slug == "" {
			slug = "conf-" + repo.Ref
		}
		r, err := s.operator(ctx, "repo", "create", "--account", m.Accounts[owner].Email, "--organization", id, "--name", "Conformance "+repo.Ref, "--slug", slug)
		if err != nil {
			return nil, err
		}
		var result struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(r["repo"], &result); err != nil {
			return nil, err
		}
		entry.ID, entry.Slug = result.ID, slug
		m.Repos[repo.Ref] = entry
	}
	return m, nil
}

func (*Adapter) Mutate(context.Context, *runner.Target, *runner.Manifest, runner.Mutation) error {
	return fmt.Errorf("Server adapter does not support administrative mutations; use Server operational qualifiers")
}

func (s *state) stop() error {
	if s.process != nil && s.process.Process != nil {
		s.process.Process.Signal(syscall.SIGTERM)
		s.process.Wait()
		s.process = nil
	}
	if s.log != nil {
		s.log.Close()
		s.log = nil
	}
	if s.root != "" {
		err := os.RemoveAll(s.root)
		s.root = ""
		return err
	}
	return nil
}
func (*Adapter) Stop(_ context.Context, t *runner.Target) error { return t.Private.(*state).stop() }
