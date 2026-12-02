package runner

import (
	"bytes"
	"io"
	"net/http"
	"time"
)

// ClientTimeout matches the unchanged client's single 30 s deadline for
// every request (profile §3.4).
const ClientTimeout = 30 * time.Second

// Client is the instrumented HTTP client (§5.3). Every exchange — success
// or transport failure — is recorded into the case evidence before the
// result returns to the caller. It never interprets responses; assertion
// is the case layer's job (§2.2 rule 1).
type Client struct {
	hc      *http.Client
	rec     *CaseRecorder
	secrets *Secrets
}

// NewClient wraps an http.Client (with or without a cookie jar) for
// evidence recording. rec may be nil only for adapter-internal traffic —
// cases must always record.
func NewClient(hc *http.Client, rec *CaseRecorder, secrets *Secrets) *Client {
	if hc.Timeout == 0 {
		hc.Timeout = ClientTimeout
	}
	return &Client{hc: hc, rec: rec, secrets: secrets}
}

// NewRecordedClient builds a client for the session (cookie jar) or API
// (bearer, jarless) role. timeout defaults to ClientTimeout (§3.4).
func NewRecordedClient(timeout time.Duration, jar http.CookieJar, rec *CaseRecorder, secrets *Secrets) *Client {
	if timeout == 0 {
		timeout = ClientTimeout
	}
	return NewClient(&http.Client{Timeout: timeout, Jar: jar}, rec, secrets)
}

// Result is one recorded exchange plus the wire response for the caller.
// Body is the raw response body (unredacted — redaction is evidence-side
// only). Err is set on transport failure; Step is the evidence seq.
type Result struct {
	Status int
	Header http.Header
	Body   []byte
	Step   int
	Err    error
}

// Do executes req. body is the exact request body sent on the wire (nil for
// no body) — the suite always builds bodies in memory (JSON envelopes and
// blob PUTs), so the recorded bytes are always the wire bytes (§5.3).
func (c *Client) Do(req *http.Request, body []byte) *Result {
	res := &Result{}

	if body != nil {
		req.Body = io.NopCloser(bytes.NewReader(body))
		req.ContentLength = int64(len(body))
	} else {
		req.Body = nil
		req.ContentLength = 0
	}

	resp, err := c.hc.Do(req)

	x := Exchange{
		Method:        req.Method,
		Path:          req.URL.RequestURI(),
		RequestHeader: req.Header,
		RequestBody:   body,
		RequestCT:     req.Header.Get("Content-Type"),
	}
	if err != nil {
		x.TransportError = err
		res.Err = err
		if c.rec != nil {
			res.Step = c.rec.RecordExchange(x)
		}
		return res
	}
	defer resp.Body.Close()
	respBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		x.TransportError = readErr
		res.Err = readErr
		if c.rec != nil {
			res.Step = c.rec.RecordExchange(x)
		}
		return res
	}

	x.Response = resp
	x.ResponseBody = respBody
	x.ResponseCT = resp.Header.Get("Content-Type")
	res.Status = resp.StatusCode
	res.Header = resp.Header
	res.Body = respBody
	if c.rec != nil {
		res.Step = c.rec.RecordExchange(x)
	}
	return res
}
