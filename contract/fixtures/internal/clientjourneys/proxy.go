package clientjourneys

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// faultProxy is a deterministic localhost reverse proxy that sits between
// the unchanged wip client subprocess and the disposable target's php -S
// origin (step-07 creation-response-loss injection, profile §5.3 J12).
//
// Every client request is forwarded upstream verbatim; every upstream
// response is read to completion (so the server-side commit is durable)
// and then EITHER relayed to the client OR dropped by hijacking and
// closing the client connection — the client observes a transport-level
// EOF/reset, exactly the "lost response" its pending-creation retry
// contract is built for (client §7, profile §5.3).
//
// All proxied exchanges are recorded into the case evidence through
// runner.CaseRecorder.RecordExchange, which applies §5.4 redaction — this
// proxy IS the wire-level instrumentation for subprocess traffic the
// in-process apiClient cannot see. Dropped exchanges are recorded with
// the real upstream response plus an X-Conformance-Fault marker header
// (evidence-side annotation only; the client never receives it) and a
// wireCall.Dropped flag in the in-memory log assertions use.
//
// The proxy→upstream leg deliberately uses context.Background(): a client
// timeout/disconnect must never cancel an in-flight upstream commit,
// otherwise the fault would be nondeterministic.
type faultProxy struct {
	upstream *url.URL
	cr       *runner.CaseRecorder

	hc *http.Client

	ln  net.Listener
	srv *http.Server

	mu     sync.Mutex
	calls  []wireCall
	faults []faultRule
}

// faultRule drops up to `remaining` responses whose request matches.
type faultRule struct {
	name      string
	match     func(method, path string) bool
	remaining int
}

// wireCall is the in-memory mirror of one recorded exchange, used by case
// assertions (byte-identical retry checks, auth-endpoint absence, ...).
// It is never serialized into evidence — the case JSON steps are.
type wireCall struct {
	Seq      int
	Method   string
	Path     string // path + query as the client sent it
	Status   int
	Dropped  bool
	ReqBody  []byte
	RespBody []byte
}

// hopHeaders are connection-specific headers never forwarded in either
// direction (§3.1 proxy hygiene). Content-Length is re-derived from the
// buffered body; Host is re-derived from the upstream URL.
var hopHeaders = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailer":             true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
	"Content-Length":      true,
	"Host":                true,
}

func newFaultProxy(upstream string, cr *runner.CaseRecorder) (*faultProxy, error) {
	u, err := url.Parse(upstream)
	if err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	p := &faultProxy{
		upstream: u,
		cr:       cr,
		hc: &http.Client{
			Timeout: 60 * time.Second,
			// The client under test never follows redirects (profile §3.1);
			// the proxy relays 3xx verbatim, so it must not either.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				// DisableCompression keeps resp.Body as the true wire bytes
				// for evidence; the client's own transport still negotiates
				// Accept-Encoding end-to-end because we forward the header.
				DisableCompression: true,
			},
		},
		ln: ln,
	}
	p.srv = &http.Server{Handler: p, ReadHeaderTimeout: 30 * time.Second}
	go func() { _ = p.srv.Serve(ln) }()
	return p, nil
}

// Origin is the loopback base URL clients use as --server / config
// connections.*.server. All client traffic lands here and is recorded.
func (p *faultProxy) Origin() string { return "http://" + p.ln.Addr().String() }

// DropResponse arms a one-shot-or-N-times fault: the next `times`
// responses to requests matching (method, path) are dropped after the
// upstream response has been fully received. path is r.URL.Path (no
// query). Deterministic: rules fire in arm order, once each.
func (p *faultProxy) DropResponse(name string, match func(method, path string) bool, times int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.faults = append(p.faults, faultRule{name: name, match: match, remaining: times})
}

// Calls returns a snapshot of the in-memory wire log.
func (p *faultProxy) Calls() []wireCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]wireCall(nil), p.calls...)
}

// Since returns wire calls recorded at index >= mark (marks come from
// len(Calls()) taken before a client invocation).
func (p *faultProxy) Since(mark int) []wireCall {
	calls := p.Calls()
	if mark > len(calls) {
		return nil
	}
	return calls[mark:]
}

// Len returns the current wire-call count (a mark for Since).
func (p *faultProxy) Len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

// Close shuts the proxy listener down. Idempotent.
func (p *faultProxy) Close() {
	if p.srv != nil {
		_ = p.srv.Close()
	}
	if p.ln != nil {
		_ = p.ln.Close()
	}
}

func (p *faultProxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	if err != nil {
		http.Error(w, "proxy: read request body: "+err.Error(), http.StatusBadGateway)
		return
	}

	// Forward upstream. context.Background() deliberately: client
	// disconnects must not cancel the server-side commit (see type doc).
	u := *p.upstream
	u.Path = r.URL.Path
	u.RawPath = ""
	u.RawQuery = r.URL.RawQuery
	upreq, err := http.NewRequestWithContext(context.Background(), r.Method, u.String(), bytes.NewReader(body))
	if err != nil {
		http.Error(w, "proxy: build upstream request: "+err.Error(), http.StatusBadGateway)
		return
	}
	upreq.Header = forwardHeader(r.Header)
	upreq.ContentLength = int64(len(body))

	resp, err := p.hc.Do(upreq)
	if err != nil {
		// Upstream transport failure: record it as an exchange error step
		// and surface a gateway error to the client.
		seq := p.cr.RecordExchange(runner.Exchange{
			Method:         r.Method,
			Path:           r.URL.RequestURI(),
			RequestHeader:  r.Header,
			RequestBody:    body,
			RequestCT:      r.Header.Get("Content-Type"),
			TransportError: err,
		})
		p.appendCall(wireCall{Seq: seq, Method: r.Method, Path: r.URL.RequestURI(), Status: 502, ReqBody: body})
		http.Error(w, "proxy: upstream request failed", http.StatusBadGateway)
		return
	}
	respBody, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		respBody = nil
	}

	// Fault decision: first armed rule that matches and has budget left.
	drop := false
	p.mu.Lock()
	for i := range p.faults {
		f := &p.faults[i]
		if f.remaining > 0 && f.match(r.Method, r.URL.Path) {
			f.remaining--
			drop = true
			break
		}
	}
	p.mu.Unlock()

	// Record the exchange. For a dropped response the recorded Response is
	// the real upstream one plus an evidence-side marker header — the
	// client never sees it (the connection is closed below).
	recHeader := resp.Header.Clone()
	if recHeader == nil {
		recHeader = http.Header{}
	}
	if drop {
		recHeader.Set("X-Conformance-Fault", "response-dropped-by-proxy")
	}
	seq := p.cr.RecordExchange(runner.Exchange{
		Method:        r.Method,
		Path:          r.URL.RequestURI(),
		RequestHeader: r.Header,
		RequestBody:   body,
		RequestCT:     r.Header.Get("Content-Type"),
		Response: &http.Response{
			Status:     resp.Status,
			StatusCode: resp.StatusCode,
			Header:     recHeader,
			Proto:      resp.Proto,
			ProtoMajor: resp.ProtoMajor,
			ProtoMinor: resp.ProtoMinor,
		},
		ResponseBody: respBody,
		ResponseCT:   resp.Header.Get("Content-Type"),
	})
	p.appendCall(wireCall{
		Seq:      seq,
		Method:   r.Method,
		Path:     r.URL.RequestURI(),
		Status:   resp.StatusCode,
		Dropped:  drop,
		ReqBody:  body,
		RespBody: respBody,
	})

	if drop {
		// The deterministic loss: upstream already committed (we read its
		// full response); the client gets a bare connection close — the
		// transport error its retry/idempotency contract handles.
		if hj, ok := w.(http.Hijacker); ok {
			conn, _, err := hj.Hijack()
			if err == nil {
				_ = conn.Close()
				return
			}
		}
		return
	}

	for k, vs := range resp.Header {
		if hopHeaders[http.CanonicalHeaderKey(k)] || k == "Content-Length" {
			continue
		}
		for _, v := range vs {
			w.Header().Add(k, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = w.Write(respBody)
}

func (p *faultProxy) appendCall(c wireCall) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, c)
}

// forwardHeader clones client headers minus hop-by-hop entries.
func forwardHeader(h http.Header) http.Header {
	out := http.Header{}
	for k, vs := range h {
		if hopHeaders[http.CanonicalHeaderKey(k)] {
			continue
		}
		out[k] = append([]string(nil), vs...)
	}
	return out
}
