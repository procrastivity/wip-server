package server

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func runOperator(args []string, stdout io.Writer) error {
	stateValue := ""
	remaining := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "--state-dir" {
			if i+1 >= len(args) {
				return errors.New("--state-dir requires a value")
			}
			stateValue = args[i+1]
			i++
			continue
		}
		if strings.HasPrefix(args[i], "--state-dir=") {
			stateValue = strings.TrimPrefix(args[i], "--state-dir=")
			continue
		}
		remaining = append(remaining, args[i])
	}
	if len(remaining) < 2 {
		return errors.New("usage: wip-server operator [--state-dir PATH] account list|create|reset-password | organization list|create|update | member list|provision|set|remove | repo list|create|update | publisher list|revoke|restore [options]")
	}
	family, action := remaining[0], remaining[1]
	flags := flag.NewFlagSet("operator "+family+" "+action, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	account := flags.String("account", "", "account email or numeric ID; omitted only when exactly one account exists")
	organization := flags.String("organization", "", "organization ULID or slug; omitted only when exactly one is visible")
	repoSelector := flags.String("repo", "", "Repo ULID or slug; omitted only when exactly one is visible")
	member := flags.String("member", "", "member account email or numeric ID")
	name := flags.String("name", "", "display name")
	email := flags.String("email", "", "account email")
	slug := flags.String("slug", "", "URL slug")
	role := flags.String("role", "member", "membership role: owner or member")
	remoteURL := flags.String("remote-url", "", "normalized remote URL")
	clearRemote := flags.Bool("clear-remote", false, "clear the Repo remote URL")
	creationKey := flags.String("creation-key", "", "exact Repo creation UUID; generated when omitted")
	passwordFile := flags.String("password-file", "", "owner-private regular file containing the password")
	publisher := flags.String("publisher", "", "exact retained publisher UUID")
	if err := flags.Parse(remaining[2:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}

	operation := family + "." + action
	params := map[string]any{
		"account":      *account,
		"organization": *organization,
		"repo":         *repoSelector,
		"member":       *member,
		"name":         *name,
		"email":        *email,
		"slug":         *slug,
		"role":         *role,
		"creation_key": *creationKey,
		"publisher":    *publisher,
	}
	switch operation {
	case "account.list", "organization.list", "repo.list", "publisher.list":
	case "publisher.revoke", "publisher.restore":
		if strings.TrimSpace(*publisher) == "" {
			return errors.New("publisher revoke/restore requires --publisher with the exact retained UUID")
		}
	case "account.create":
		if strings.TrimSpace(*name) == "" || strings.TrimSpace(*email) == "" {
			return errors.New("account create requires --name and --email")
		}
		password, err := readProtectedPassword(*passwordFile)
		if err != nil {
			return err
		}
		params["password"] = password
	case "account.reset-password":
		password, err := readProtectedPassword(*passwordFile)
		if err != nil {
			return err
		}
		params["password"] = password
	case "organization.create":
		if strings.TrimSpace(*name) == "" || strings.TrimSpace(*slug) == "" {
			return errors.New("organization create requires --name and --slug")
		}
	case "organization.update":
		if strings.TrimSpace(*name) == "" {
			return errors.New("organization update requires --name")
		}
	case "member.provision", "member.set":
		if *role != "owner" && *role != "member" {
			return errors.New("member provision/set requires --role owner or member")
		}
	case "member.list", "member.remove":
	case "repo.create":
		if strings.TrimSpace(*name) == "" || strings.TrimSpace(*slug) == "" {
			return errors.New("repo create requires --name and --slug")
		}
		if *remoteURL != "" {
			params["remote_url"] = *remoteURL
		}
	case "repo.update":
		if strings.TrimSpace(*name) == "" && *remoteURL == "" && !*clearRemote {
			return errors.New("repo update requires --name, --remote-url, or --clear-remote")
		}
		if *remoteURL != "" || *clearRemote {
			params["remote_url"] = *remoteURL
		}
	default:
		return fmt.Errorf("unknown operator command %q; use account list/create/reset-password, organization list/create/update, member list/provision/set/remove, repo list/create/update, or publisher list/revoke/restore", family+" "+action)
	}

	stateDir, err := resolveStateDir(stateValue)
	if err != nil {
		return err
	}
	return operatorCall(stateDir, operation, params, stdout)
}

func readProtectedPassword(path string) (string, error) {
	if path == "" {
		return "", errors.New("password input requires --password-file; passwords are not accepted as command arguments")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", fmt.Errorf("password file is unavailable: %w", err)
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !ok || owner.Uid != uint32(os.Geteuid()) {
		return "", errors.New("password file must be an owner-private regular file (0600, not a symlink)")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open password file: %w", err)
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return "", errors.New("password file changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return "", fmt.Errorf("read password file: %w", err)
	}
	if len(raw) > 4096 {
		return "", errors.New("password file is too large")
	}
	password := strings.TrimRight(string(raw), "\r\n")
	if password == "" {
		return "", errors.New("password file is empty")
	}
	return password, nil
}

func operatorCall(stateDir, operation string, params map[string]any, stdout io.Writer) error {
	if err := requirePrivateDir(stateDir); err != nil {
		return err
	}
	identity, err := readInstanceIdentity(stateDir)
	if err != nil {
		return err
	}
	path := filepath.Join(stateDir, operatorSocketFile)
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("operator socket is unavailable; is this server instance running: %w", err)
	}
	if !socketOwnerValid(info) {
		return errors.New("operator socket is not an owner-owned socket; refusing to use it")
	}
	conn, err := net.DialTimeout("unix", path, 5_000_000_000)
	if err != nil {
		return fmt.Errorf("connect operator socket: %w", err)
	}
	defer conn.Close()
	request := operatorRequest{Protocol: operatorProtocol, RuntimeID: identity, Operation: operation, Params: params}
	if err := json.NewEncoder(conn).Encode(request); err != nil {
		return fmt.Errorf("send operator request: %w", err)
	}
	var response operatorResponse
	if err := json.NewDecoder(io.LimitReader(conn, 4<<20)).Decode(&response); err != nil {
		return fmt.Errorf("read operator response: %w", err)
	}
	if response.RuntimeID != identity {
		return errors.New("operator response came from a different server instance")
	}
	if !response.OK {
		if response.Error == "" {
			return errors.New("operator request failed without a server error")
		}
		return errors.New(response.Error)
	}
	encoded, err := json.MarshalIndent(map[string]any{
		"runtime_id": response.RuntimeID,
		"operation":  operation,
		"result":     response.Result,
	}, "", "  ")
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(stdout, string(encoded))
	return err
}
