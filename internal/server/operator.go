package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/procrastivity/wip-sync/shared"
)

const (
	operatorSocketFile = "operator.sock"
	instanceFile       = "instance"
	operatorProtocol   = 1
)

type operatorRequest struct {
	Protocol  int            `json:"protocol"`
	RuntimeID string         `json:"runtime_id"`
	Operation string         `json:"operation"`
	Params    map[string]any `json:"params"`
}

type operatorResponse struct {
	Protocol  int    `json:"protocol"`
	RuntimeID string `json:"runtime_id"`
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	Result    any    `json:"result,omitempty"`
}

type operatorServer struct {
	listener   *net.UnixListener
	path       string
	socketFile os.FileInfo
	identity   string
	foundation *shared.Foundation
	ctx        context.Context

	closeOnce  sync.Once
	acceptDone chan struct{}
	wg         sync.WaitGroup
	closeErr   error
}

func writeInstanceIdentity(stateDir, runtimeID string) error {
	path := filepath.Join(stateDir, instanceFile)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create instance identity file: %w", err)
	}
	_, writeErr := file.WriteString(runtimeID + "\n")
	closeErr := file.Close()
	if writeErr != nil {
		return fmt.Errorf("write instance identity: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close instance identity: %w", closeErr)
	}
	return nil
}

func readInstanceIdentity(stateDir string) (string, error) {
	path := filepath.Join(stateDir, instanceFile)
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("instance identity is unavailable: %w", err)
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !ok || owner.Uid != uint32(os.Geteuid()) {
		return "", errors.New("instance identity must be an owner-private regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open instance identity: %w", err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", errors.New("instance identity changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(file, 128))
	if err != nil {
		return "", fmt.Errorf("read instance identity: %w", err)
	}
	identity := strings.TrimSpace(string(raw))
	if !validRuntimeID(identity) {
		return "", errors.New("instance identity is invalid")
	}
	return identity, nil
}

func validateInstanceIdentity(stateDir, runtimeID string) error {
	stored, err := readInstanceIdentity(stateDir)
	// Called only after validating the existing database under exclusive state
	// ownership. Pre-operator state has no sidecar; retain its durable identity.
	if errors.Is(err, os.ErrNotExist) {
		return writeInstanceIdentity(stateDir, runtimeID)
	}
	if err != nil {
		return err
	}
	if stored != runtimeID {
		return errors.New("instance identity file does not match state runtime identity")
	}
	return nil
}

func socketOwnerValid(info os.FileInfo) bool {
	owner, ok := info.Sys().(*syscall.Stat_t)
	return ok && owner.Uid == uint32(os.Geteuid()) && info.Mode()&os.ModeSocket != 0
}

func removeStaleOperatorSocket(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("inspect operator socket: %w", err)
	}
	if info.Mode()&os.ModeSocket == 0 {
		return errors.New("operator socket path exists and is not a socket; refusing to replace it")
	}
	if !socketOwnerValid(info) {
		return errors.New("operator socket is not owned by this user; refusing to replace it")
	}
	conn, dialErr := net.DialTimeout("unix", path, 200*time.Millisecond)
	if dialErr == nil {
		_ = conn.Close()
		return errors.New("operator socket is already accepting connections")
	}
	if !errors.Is(dialErr, syscall.ECONNREFUSED) && !strings.Contains(dialErr.Error(), "connection refused") {
		return fmt.Errorf("operator socket state is uncertain: %w", dialErr)
	}
	again, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, again) {
		return errors.New("operator socket changed while validating stale endpoint")
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("remove stale owner-private operator socket: %w", err)
	}
	return nil
}

func startOperatorSocket(stateDir, runtimeID string, foundation *shared.Foundation) (*operatorServer, error) {
	path := filepath.Join(stateDir, operatorSocketFile)
	if err := removeStaleOperatorSocket(path); err != nil {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, fmt.Errorf("listen on operator socket: %w", err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("make operator socket owner-private: %w", err)
	}
	info, err := os.Lstat(path)
	if err != nil || !socketOwnerValid(info) {
		_ = listener.Close()
		return nil, errors.New("created operator endpoint is not an owner-owned socket")
	}
	// Close must not unlink a replacement before our identity-checked cleanup.
	listener.SetUnlinkOnClose(false)
	s := &operatorServer{
		listener:   listener,
		path:       path,
		socketFile: info,
		identity:   runtimeID,
		foundation: foundation,
		ctx:        foundation.Assembly.Context(context.Background()),
		acceptDone: make(chan struct{}),
	}
	go s.acceptLoop()
	return s, nil
}

func (s *operatorServer) acceptLoop() {
	defer close(s.acceptDone)
	for {
		conn, err := s.listener.AcceptUnix()
		if err != nil {
			return
		}
		s.wg.Add(1)
		go s.handle(conn)
	}
}

func unixPeerIsOwner(conn *net.UnixConn) bool {
	raw, err := conn.SyscallConn()
	if err != nil {
		return false
	}
	var cred *syscall.Ucred
	var credErr error
	controlErr := raw.Control(func(fd uintptr) {
		cred, credErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	})
	return controlErr == nil && credErr == nil && cred != nil && cred.Uid == uint32(os.Geteuid())
}

func (s *operatorServer) handle(conn *net.UnixConn) {
	defer s.wg.Done()
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	if !unixPeerIsOwner(conn) {
		return
	}
	var req operatorRequest
	if err := json.NewDecoder(io.LimitReader(conn, 1<<20)).Decode(&req); err != nil {
		_ = json.NewEncoder(conn).Encode(operatorResponse{Protocol: operatorProtocol, RuntimeID: s.identity, Error: "invalid operator request"})
		return
	}
	res := operatorResponse{Protocol: operatorProtocol, RuntimeID: s.identity}
	if req.Protocol != operatorProtocol {
		res.Error = "unsupported operator protocol"
	} else if req.RuntimeID != s.identity {
		res.Error = "operator request targets a different server instance"
	} else {
		result, err := s.dispatch(req.Operation, req.Params)
		if err != nil {
			res.Error = err.Error()
		} else {
			res.OK = true
			res.Result = result
		}
	}
	_ = json.NewEncoder(conn).Encode(res)
}

func (s *operatorServer) Close() error {
	s.closeOnce.Do(func() {
		_ = s.listener.Close()
		<-s.acceptDone
		s.wg.Wait()
		info, err := os.Lstat(s.path)
		if err == nil && os.SameFile(s.socketFile, info) && socketOwnerValid(info) {
			s.closeErr = os.Remove(s.path)
		}
	})
	return s.closeErr
}

func stringParam(params map[string]any, key string) string {
	value, _ := params[key].(string)
	return value
}

func listAllAccounts(ctx context.Context, f *shared.Foundation) ([]shared.User, error) {
	var out []shared.User
	for page := 1; ; page++ {
		users, total, err := f.ListAccounts(ctx, page, 100)
		if err != nil {
			return nil, err
		}
		out = append(out, users...)
		if len(out) >= total || len(users) == 0 {
			return out, nil
		}
	}
}

func resolveAccount(ctx context.Context, f *shared.Foundation, selector string) (shared.User, error) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		accounts, err := listAllAccounts(ctx, f)
		if err != nil {
			return shared.User{}, err
		}
		if len(accounts) == 1 {
			return accounts[0], nil
		}
		if len(accounts) == 0 {
			return shared.User{}, errors.New("no account exists; explicit target cannot be resolved")
		}
		return shared.User{}, errors.New("account target is ambiguous; pass --account")
	}
	if id, err := strconv.ParseInt(selector, 10, 64); err == nil {
		return f.LoadUser(ctx, id)
	}
	return f.LoadAccountByEmail(ctx, selector)
}

func listAllOrganizations(ctx context.Context, f *shared.Foundation, userID int64) ([]shared.Organization, error) {
	var out []shared.Organization
	for page := 1; ; page++ {
		orgs, total, err := f.ListOrganizations(ctx, userID, page, 100)
		if err != nil {
			return nil, err
		}
		out = append(out, orgs...)
		if len(out) >= total || len(orgs) == 0 {
			return out, nil
		}
	}
}

func resolveOrganization(ctx context.Context, f *shared.Foundation, userID int64, selector string) (shared.Organization, error) {
	orgs, err := listAllOrganizations(ctx, f, userID)
	if err != nil {
		return shared.Organization{}, err
	}
	selector = strings.TrimSpace(selector)
	if selector == "" {
		if len(orgs) == 1 {
			return orgs[0], nil
		}
		if len(orgs) == 0 {
			return shared.Organization{}, errors.New("no organization is visible; explicit target cannot be resolved")
		}
		return shared.Organization{}, errors.New("organization target is ambiguous; pass --organization")
	}
	var matches []shared.Organization
	for _, org := range orgs {
		if org.ID == selector || org.Slug == selector {
			matches = append(matches, org)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) == 0 {
		return shared.Organization{}, shared.ErrNotFound
	}
	return shared.Organization{}, errors.New("organization selector is ambiguous")
}

func listAllRepos(ctx context.Context, f *shared.Foundation, orgID string, userID int64) ([]shared.Repo, error) {
	var out []shared.Repo
	for page := 1; ; page++ {
		repos, total, err := f.ListRepos(ctx, orgID, userID, page, 100)
		if err != nil {
			return nil, err
		}
		out = append(out, repos...)
		if len(out) >= total || len(repos) == 0 {
			return out, nil
		}
	}
}

func resolveRepo(ctx context.Context, f *shared.Foundation, org shared.Organization, userID int64, selector string) (shared.Repo, error) {
	repos, err := listAllRepos(ctx, f, org.ID, userID)
	if err != nil {
		return shared.Repo{}, err
	}
	selector = strings.TrimSpace(selector)
	if selector == "" {
		if len(repos) == 1 {
			return repos[0], nil
		}
		if len(repos) == 0 {
			return shared.Repo{}, errors.New("no Repo is visible; explicit target cannot be resolved")
		}
		return shared.Repo{}, errors.New("Repo target is ambiguous; pass --repo")
	}
	var matches []shared.Repo
	for _, repo := range repos {
		if repo.ID == selector || repo.Slug == selector {
			matches = append(matches, repo)
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	if len(matches) == 0 {
		return shared.Repo{}, shared.ErrNotFound
	}
	return shared.Repo{}, errors.New("Repo selector is ambiguous")
}

func targetSummary(user shared.User, org *shared.Organization, repo *shared.Repo) map[string]any {
	out := map[string]any{"account": map[string]any{"id": user.ID, "email": user.Email, "name": user.Name}}
	if org != nil {
		out["organization"] = map[string]any{"id": org.ID, "slug": org.Slug, "name": org.Name, "kind": org.Kind}
	}
	if repo != nil {
		out["repo"] = map[string]any{"id": repo.ID, "slug": repo.Slug, "name": repo.Name}
	}
	return out
}

func newCreationKey() (string, error) { return newRuntimeID() }

func (s *operatorServer) dispatch(operation string, params map[string]any) (any, error) {
	ctx := s.ctx
	f := s.foundation
	switch operation {
	case "account.list":
		accounts, err := listAllAccounts(ctx, f)
		if err != nil {
			return nil, err
		}
		return map[string]any{"accounts": accounts}, nil
	case "account.create":
		user, err := f.ProvisionAccount(ctx, stringParam(params, "name"), stringParam(params, "email"), stringParam(params, "password"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"account": user}, nil
	case "account.reset-password":
		user, err := resolveAccount(ctx, f, stringParam(params, "account"))
		if err != nil {
			return nil, err
		}
		if err := f.RecoverAccount(ctx, user.ID, stringParam(params, "password")); err != nil {
			return nil, err
		}
		return map[string]any{"target": targetSummary(user, nil, nil), "recovered": true}, nil
	case "organization.list":
		user, err := resolveAccount(ctx, f, stringParam(params, "account"))
		if err != nil {
			return nil, err
		}
		orgs, err := listAllOrganizations(ctx, f, user.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"target": targetSummary(user, nil, nil), "organizations": orgs}, nil
	case "organization.create":
		user, err := resolveAccount(ctx, f, stringParam(params, "account"))
		if err != nil {
			return nil, err
		}
		org, err := f.CreateSharedOrganization(ctx, user.ID, stringParam(params, "name"), stringParam(params, "slug"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"target": targetSummary(user, &org, nil), "organization": org}, nil
	case "organization.update":
		user, org, err := s.resolveAccountOrganization(params)
		if err != nil {
			return nil, err
		}
		updated, err := f.UpdateOrganization(ctx, org.ID, user.ID, stringParam(params, "name"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"target": targetSummary(user, &updated, nil), "organization": updated}, nil
	case "member.list":
		user, org, err := s.resolveAccountOrganization(params)
		if err != nil {
			return nil, err
		}
		var members []shared.Member
		for page := 1; ; page++ {
			pageMembers, total, err := f.ListMembers(ctx, org.ID, user.ID, page, 100)
			if err != nil {
				return nil, err
			}
			members = append(members, pageMembers...)
			if len(members) >= total || len(pageMembers) == 0 {
				break
			}
		}
		return map[string]any{"target": targetSummary(user, &org, nil), "members": members}, nil
	case "member.provision", "member.set", "member.remove":
		return s.dispatchMember(operation, params)
	case "repo.list":
		user, org, err := s.resolveAccountOrganization(params)
		if err != nil {
			return nil, err
		}
		repos, err := listAllRepos(ctx, f, org.ID, user.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"target": targetSummary(user, &org, nil), "repos": repos}, nil
	case "repo.create":
		user, org, err := s.resolveAccountOrganization(params)
		if err != nil {
			return nil, err
		}
		creationKey := stringParam(params, "creation_key")
		if creationKey == "" {
			creationKey, err = newCreationKey()
			if err != nil {
				return nil, err
			}
		}
		var remote *string
		if value := stringParam(params, "remote_url"); value != "" {
			remote = &value
		}
		repo, created, err := f.CreateRepo(ctx, org.ID, user.ID, shared.RepoInput{Name: stringParam(params, "name"), Slug: stringParam(params, "slug"), RemoteURL: remote, CreationKey: creationKey})
		if err != nil {
			return nil, err
		}
		return map[string]any{"target": targetSummary(user, &org, &repo), "repo": repo, "created": created}, nil
	case "repo.update":
		user, org, repo, err := s.resolveAccountOrganizationRepo(params)
		if err != nil {
			return nil, err
		}
		var name *string
		if value := stringParam(params, "name"); value != "" {
			name = &value
		}
		var remote *string
		remotePresent := false
		if value, ok := params["remote_url"]; ok {
			remotePresent = true
			if text, ok := value.(string); ok && value != nil {
				remote = &text
			}
		}
		updated, err := f.UpdateRepo(ctx, org.ID, repo.ID, user.ID, name, remote, remotePresent)
		if err != nil {
			return nil, err
		}
		return map[string]any{"target": targetSummary(user, &org, &updated), "repo": updated}, nil
	case "publisher.list", "publisher.revoke", "publisher.restore":
		user, org, repo, err := s.resolveAccountOrganizationRepo(params)
		if err != nil {
			return nil, err
		}
		publisher := stringParam(params, "publisher")
		switch operation {
		case "publisher.revoke":
			err = f.RevokePublisher(ctx, org.ID, repo.ID, user.ID, publisher)
		case "publisher.restore":
			// The owner-private operator is the only restoration authority.
			// It does not transfer the registration to the selected account.
			err = f.RestorePublisher(ctx, org.ID, repo.ID, publisher)
		}
		if err != nil {
			return nil, err
		}
		publishers, err := f.ListPublishers(ctx, org.ID, repo.ID, user.ID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"target": targetSummary(user, &org, &repo), "publishers": publishers}, nil
	default:
		return nil, fmt.Errorf("unknown operator operation %q", operation)
	}
}

func (s *operatorServer) resolveAccountOrganization(params map[string]any) (shared.User, shared.Organization, error) {
	user, err := resolveAccount(s.ctx, s.foundation, stringParam(params, "account"))
	if err != nil {
		return shared.User{}, shared.Organization{}, err
	}
	org, err := resolveOrganization(s.ctx, s.foundation, user.ID, stringParam(params, "organization"))
	if err != nil {
		return shared.User{}, shared.Organization{}, err
	}
	return user, org, nil
}

func (s *operatorServer) resolveAccountOrganizationRepo(params map[string]any) (shared.User, shared.Organization, shared.Repo, error) {
	user, org, err := s.resolveAccountOrganization(params)
	if err != nil {
		return shared.User{}, shared.Organization{}, shared.Repo{}, err
	}
	repo, err := resolveRepo(s.ctx, s.foundation, org, user.ID, stringParam(params, "repo"))
	if err != nil {
		return shared.User{}, shared.Organization{}, shared.Repo{}, err
	}
	return user, org, repo, nil
}

func (s *operatorServer) dispatchMember(operation string, params map[string]any) (any, error) {
	user, org, err := s.resolveAccountOrganization(params)
	if err != nil {
		return nil, err
	}
	memberSelector := stringParam(params, "member")
	if memberSelector == "" {
		return nil, errors.New("member target is required; pass --member")
	}
	member, err := resolveAccount(s.ctx, s.foundation, memberSelector)
	if err != nil {
		return nil, err
	}
	if operation == "member.remove" {
		if err := s.foundation.RemoveMember(s.ctx, org.ID, user.ID, member.ID); err != nil {
			return nil, err
		}
		return map[string]any{"target": targetSummary(user, &org, nil), "member": map[string]any{"id": member.ID, "email": member.Email}, "removed": true}, nil
	}
	if operation == "member.provision" {
		if err := s.foundation.ProvisionMembership(s.ctx, org.ID, member.ID, stringParam(params, "role")); err != nil {
			return nil, err
		}
		return map[string]any{"target": targetSummary(user, &org, nil), "member": map[string]any{"id": member.ID, "email": member.Email, "role": stringParam(params, "role")}, "provisioned": true}, nil
	}
	if err := s.foundation.SetMemberRole(s.ctx, org.ID, user.ID, member.ID, stringParam(params, "role")); err != nil {
		return nil, err
	}
	return map[string]any{"target": targetSummary(user, &org, nil), "member": map[string]any{"id": member.ID, "email": member.Email, "role": stringParam(params, "role")}}, nil
}
