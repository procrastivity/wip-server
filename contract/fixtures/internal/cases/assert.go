package cases

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/procrastivity/wip-server/contract/fixtures/internal/runner"
)

// This file implements the §6.1 assertion vocabulary. Every assertion is
// two-expectation: a baseline pin (what the pinned baseline revision
// actually returns, §11.1) and a contract envelope (what the profile
// requires of ANY conforming server). Verdicts:
//
//	observed == baseline            → pass
//	observed ∈ contract, ≠ baseline → divergence (§6.2, never a test failure)
//	otherwise                       → fail
//
// A divergence is evidence of baseline≠contract, not of non-conformance.

// StatusMatcher is the contract envelope half of a status assertion.
type StatusMatcher struct {
	kind  string // "exact" | "in" | "class"
	code  int    // exact
	codes map[int]bool
	class string
}

// ExactStatus builds a matcher accepting only the given status.
func ExactStatus(code int) StatusMatcher {
	return StatusMatcher{kind: "exact", code: code}
}

// StatusIn builds a matcher accepting any listed status.
func StatusIn(codes ...int) StatusMatcher {
	m := StatusMatcher{kind: "in", codes: map[int]bool{}}
	for _, c := range codes {
		m.codes[c] = true
	}
	return m
}

// StatusClass builds a matcher for a status class: "1xx".."5xx", "<500",
// ">=500", or "any".
func StatusClass(class string) StatusMatcher {
	return StatusMatcher{kind: "class", class: class}
}

// AnyStatus accepts every status (used when only "a response arrived" is
// contractually required; combine with semantic asserts for meaning).
func AnyStatus() StatusMatcher { return StatusMatcher{kind: "class", class: "any"} }

// Matches reports whether status is inside the contract envelope.
func (m StatusMatcher) Matches(status int) bool {
	switch m.kind {
	case "exact":
		return status == m.code
	case "in":
		return m.codes[status]
	case "class":
		switch m.class {
		case "any":
			return true
		case "<500":
			return status < 500
		case ">=500":
			return status >= 500
		}
		if len(m.class) == 3 && m.class[2] == 'x' {
			want, err := strconv.Atoi(m.class[:1])
			return err == nil && status/100 == want
		}
	}
	return false
}

// contractJSON renders the matcher for the assert's expect block.
func (m StatusMatcher) contractJSON() any {
	switch m.kind {
	case "exact":
		return map[string]any{"status": m.code}
	case "in":
		codes := make([]int, 0, len(m.codes))
		for c := range m.codes {
			codes = append(codes, c)
		}
		return map[string]any{"status_in": codes}
	case "class":
		return map[string]any{"status_class": m.class}
	}
	return nil
}

// expectStatus records a §6.1 status assertion on the step that produced
// res. baseline is the pinned baseline-revision status (§11.1); pass 0 for
// an unpinned baseline (match ⇒ pass, miss ⇒ fail — no divergence axis).
func (s *Session) expectStatus(res *runner.Result, baseline int, contract StatusMatcher, note string) {
	s.t.Helper()
	if res == nil || res.Step == 0 {
		s.t.Fatalf("cases %s: status assertion without a recorded step", s.ID)
	}
	observed := res.Status
	verdict := runner.VerdictFail
	var detail string
	switch {
	case baseline > 0 && observed == baseline:
		verdict = runner.VerdictPass
		detail = fmt.Sprintf("status %d == baseline pin %d", observed, baseline)
	case baseline <= 0 && contract.Matches(observed):
		verdict = runner.VerdictPass
		detail = fmt.Sprintf("status %d inside contract (unpinned baseline)", observed)
	case contract.Matches(observed):
		verdict = runner.VerdictDivergence
		detail = fmt.Sprintf("status %d != baseline %d but inside contract envelope", observed, baseline)
	default:
		detail = fmt.Sprintf("status %d violates contract (baseline %d)", observed, baseline)
	}
	if note != "" {
		detail += " — " + note
	}
	expect := map[string]any{"baseline": baseline, "contract": contract.contractJSON()}
	s.cr.AddAssert(res.Step, runner.Assert{
		Kind:     "status",
		Expect:   expect,
		Observed: observed,
		Verdict:  verdict,
		Detail:   detail,
	})
	if verdict == runner.VerdictDivergence {
		s.recorder.AddDivergence(runner.Divergence{
			Case:         s.ID,
			Step:         res.Step,
			ProfileRef:   s.ProfileRef,
			Expectation:  expect,
			Observed:     divergenceObserved(res),
			Status:       runner.DivOpen,
			Notes:        detail,
			EvidenceRefs: []string{fmt.Sprintf("cases/%s#steps[%d]", runner.CaseFileName(s.ID), res.Step)},
		})
	}
	// A fail verdict does not abort the case — the case decides whether to
	// continue (evidence of later steps may still be valuable).
}

// WantStatusExact asserts observed == baseline exactly; the contract
// envelope is the same single code, so any deviation is a fail (§11.1 —
// use where the profile requires this exact status).
func (s *Session) WantStatusExact(res *runner.Result, baseline int, note string) {
	s.expectStatus(res, baseline, ExactStatus(baseline), note)
}

// WantStatusIn asserts the baseline pin while allowing the listed contract
// statuses: baseline ⇒ pass, other listed ⇒ divergence, else fail.
func (s *Session) WantStatusIn(res *runner.Result, baseline int, contract ...int) {
	s.expectStatus(res, baseline, StatusIn(contract...), "")
}

// WantStatusClass asserts the baseline pin while allowing the named status
// class ("2xx", "<500", ...): baseline ⇒ pass, class ⇒ divergence, else fail.
func (s *Session) WantStatusClass(res *runner.Result, baseline int, class string) {
	s.expectStatus(res, baseline, StatusClass(class), "")
}

// ExpectStatus is the fully general form: arbitrary baseline pin plus an
// arbitrary contract matcher.
func (s *Session) ExpectStatus(res *runner.Result, baseline int, contract StatusMatcher, note string) {
	s.expectStatus(res, baseline, contract, note)
}

// Assert records a pass/fail semantic assertion on a step (§6.1 kind
// other than status — feed contiguity, byte equality, JSON shape). ok=false
// is a fail verdict: semantic REQUIRED properties have no divergence axis.
func (s *Session) Assert(stepSeq int, kind string, expect, observed any, ok bool, detail string) {
	s.t.Helper()
	verdict := runner.VerdictPass
	if !ok {
		verdict = runner.VerdictFail
	}
	s.cr.AddAssert(stepSeq, runner.Assert{
		Kind:     kind,
		Expect:   expect,
		Observed: observed,
		Verdict:  verdict,
		Detail:   detail,
	})
}

// AssertContract records a semantic assertion with a contract envelope:
// observed matching expect is a pass; matching only the contract (a wider
// set the case describes) is a divergence; neither is a fail.
// contractCheck reports whether observed is inside the contract envelope.
func (s *Session) AssertContract(stepSeq int, kind string, expect, observed, contractObserved any, inContract bool, detail string) {
	s.t.Helper()
	verdict := runner.VerdictFail
	switch {
	case assertEqual(expect, observed):
		verdict = runner.VerdictPass
	case inContract:
		verdict = runner.VerdictDivergence
	}
	s.cr.AddAssert(stepSeq, runner.Assert{
		Kind:     kind,
		Expect:   expect,
		Observed: observed,
		Verdict:  verdict,
		Detail:   detail,
	})
	if verdict == runner.VerdictDivergence {
		s.recorder.AddDivergence(runner.Divergence{
			Case:         s.ID,
			Step:         stepSeq,
			ProfileRef:   s.ProfileRef,
			Expectation:  expect,
			Observed:     contractObserved,
			Status:       runner.DivOpen,
			Notes:        detail,
			EvidenceRefs: []string{fmt.Sprintf("cases/%s#steps[%d]", runner.CaseFileName(s.ID), stepSeq)},
		})
	}
}

// divergenceObserved renders the §6.2 observed block for a status
// divergence: status plus the response body's wire sha256/bytes.
func divergenceObserved(res *runner.Result) map[string]any {
	out := map[string]any{}
	if res == nil {
		return out
	}
	out["status"] = res.Status
	out["body_sha256"] = runner.SHA256Hex(res.Body)
	out["body_bytes"] = len(res.Body)
	return out
}

// assertEqual compares two JSON-ish values for the pass axis.
func assertEqual(a, b any) bool {
	return fmt.Sprintf("%v", a) == fmt.Sprintf("%v", b)
}

// assertDetail joins detail fragments for messages.
func assertDetail(parts ...string) string {
	var keep []string
	for _, p := range parts {
		if p != "" {
			keep = append(keep, p)
		}
	}
	return strings.Join(keep, "; ")
}
