package cloud

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

//go:embed overlap.php
var overlapRouter []byte

func (s *state) overlapRouter() (string, error) {
	s.probe = filepath.Join(s.tempDir, "probe")
	if err := os.Mkdir(s.probe, 0700); err != nil {
		return "", err
	}
	file := filepath.Join(s.tempDir, "overlap.php")
	return file, os.WriteFile(file, overlapRouter, 0600)
}

// PHP's prefork dev server can accept multiple peers into one blocked worker
// while other workers remain idle. Route tagged requests to isolated workers
// so observed lock overlap is not dependent on that accept scheduling.
func (s *state) overlapGateway(ordinary, router string) *httptest.Server {
	upstream, _ := url.Parse(ordinary)
	normal := httputil.NewSingleHostReverseProxy(upstream)
	var startup sync.Mutex
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Wip-Conformance-Request") == "" {
			normal.ServeHTTP(w, r)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
		defer cancel()
		id := r.Header.Get("X-Wip-Conformance-Request")
		// Reserve/start/identify one listener at a time, then release the
		// startup lock before forwarding. The operation itself is concurrent.
		startup.Lock()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			startup.Unlock()
			http.Error(w, "overlap worker port failed", 502)
			return
		}
		addr := listener.Addr().String()
		listener.Close()
		cmd := s.command(ctx, "php", "-S", addr, "-t", "public", router)
		cmd.Dir = s.cloudPath
		for _, env := range s.env {
			if !strings.HasPrefix(env, "PHP_CLI_SERVER_WORKERS=") {
				cmd.Env = append(cmd.Env, env)
			}
		}
		cmd.Env = append(cmd.Env, "WIP_CONFORMANCE_PROBE_DIR="+s.probe, "WIP_CONFORMANCE_WORKER_ID="+id)
		cmd.Stdout, cmd.Stderr = s.server.Stdout, s.server.Stderr
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		// env_wrapper may launch PHP as a child rather than exec it. Apply
		// normal completion AND context cancellation to the entire group.
		cmd.Cancel = func() error {
			err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		if err := cmd.Start(); err != nil {
			startup.Unlock()
			http.Error(w, "overlap worker start failed", 502)
			return
		}
		fmt.Fprintf(s.server.Stdout, "overlap worker request=%s pid=%d address=%s started\n", id, cmd.Process.Pid, addr)
		defer func() {
			cmd.Cancel()
			err := cmd.Wait()
			fmt.Fprintf(s.server.Stdout, "overlap worker request=%s pid=%d stopped: %v\n", id, cmd.Process.Pid, err)
		}()
		ready, stop := context.WithTimeout(ctx, 3*time.Second)
		defer stop()
		transport := &http.Transport{DisableKeepAlives: true, DisableCompression: true}
		defer transport.CloseIdleConnections()
		client := &http.Client{Transport: transport, Timeout: 500 * time.Millisecond}
		err = runner.PollOverlap(ready, func() (bool, error) {
			req, _ := http.NewRequestWithContext(ready, "GET", "http://"+addr+"/up", nil)
			response, err := client.Do(req)
			if err != nil {
				return false, nil
			}
			response.Body.Close()
			return response.StatusCode == 200 && response.Header.Get("X-Wip-Conformance-Worker") == id, nil
		})
		startup.Unlock()
		if err != nil {
			http.Error(w, "overlap worker readiness failed", 502)
			return
		}
		target, _ := url.Parse("http://" + addr)
		proxy := httputil.NewSingleHostReverseProxy(target)
		proxy.Transport = transport
		proxy.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
			fmt.Fprintf(s.server.Stdout, "overlap worker request=%s address=%s proxy failed: %v\n", id, addr, err)
			http.Error(w, "overlap worker transport failed", 502)
		}
		proxy.ServeHTTP(w, r)
	}))
}

func (*Adapter) ArmOverlap(t *runner.Target, writer, mode string) (*runner.Overlap, error) {
	s := t.Private.(*state)
	if s.probe == "" {
		return nil, fmt.Errorf("overlap_probe must be enabled on disposable Cloud target")
	}
	if err := os.WriteFile(filepath.Join(s.probe, writer+".hold"), []byte(mode), 0600); err != nil {
		return nil, err
	}
	o := &runner.Overlap{Directory: s.probe, Writer: writer}
	o.Blocking = func(ctx context.Context, peers []string) (any, error) {
		var held struct {
			PID int `json:"pid"`
		}
		data, err := os.ReadFile(filepath.Join(s.probe, writer+".held"))
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &held); err != nil {
			return nil, err
		}
		type activity struct {
			PID      int    `json:"pid"`
			Name     string `json:"application_name"`
			Wait     string `json:"wait_event_type"`
			State    string `json:"state"`
			Blockers []int  `json:"blockers"`
		}
		var rows []activity
		err = runner.PollOverlap(ctx, func() (bool, error) {
			out, err := s.run(ctx, "", "psql", "-h", s.cfg.PGHost, "-p", s.cfg.PGPort, "-d", s.dbName, "-tAc",
				`select coalesce(json_agg(a), '[]') from (select pid,application_name,wait_event_type,state,pg_blocking_pids(pid) as blockers from pg_stat_activity where datname=current_database()) a`)
			if err != nil {
				return false, fmt.Errorf("observe PostgreSQL locks: %w", err)
			}
			if err := json.Unmarshal(out, &rows); err != nil {
				return false, err
			}
			byPID, byName := map[int]activity{}, map[string]activity{}
			for _, row := range rows {
				byPID[row.PID], byName[row.Name] = row, row
			}
			if byPID[held.PID].State != "idle in transaction" {
				return false, nil
			}
			for _, id := range peers {
				peer := byName["wip-conformance-"+id]
				if peer.Wait != "Lock" {
					return false, nil
				}
				// Tuple-lock queues can put another waiter between a peer and
				// the holder. Require the observed blocking chain to reach it.
				queue, seen, reaches := append([]int{}, peer.Blockers...), map[int]bool{}, false
				for len(queue) != 0 {
					pid := queue[0]
					queue = queue[1:]
					if pid == held.PID {
						reaches = true
						break
					}
					if !seen[pid] {
						seen[pid] = true
						queue = append(queue, byPID[pid].Blockers...)
					}
				}
				if !reaches {
					return false, nil
				}
			}
			return true, nil
		})
		return map[string]any{"boundary": "PostgreSQL lock waits reaching held transaction", "holder_pid": held.PID, "peers": peers, "activity": rows}, err
	}
	return o, nil
}

func overlapHash() string { return fmt.Sprintf("%x", sha256.Sum256(overlapRouter)) }
