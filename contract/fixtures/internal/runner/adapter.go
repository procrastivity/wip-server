// Package runner implements the conformance harness core: target
// descriptors, the instrumented HTTP client, the evidence recorder, and the
// Adapter contract every target implementation satisfies.
//
// Design of record: contract/conformance/setup-and-evidence.md. Section
// references below (§x.y) point into that document.
package runner

import (
	"context"
	"encoding/json"
)

// Adapter is the provisioning boundary between the shared case suite and a
// target under test (§2.1, §2.2). Adapters provision ONLY through
// host-local administration — never by calling the public API surface under
// test — and must refuse non-disposable state.
type Adapter interface {
	// Name identifies the adapter ("cloud", "wip-server") — the descriptor's
	// adapter: field selects it via the registry.
	Name() string
	// Version is the adapter implementation version, recorded in evidence.
	Version() string
	// Start brings up a fresh disposable target. It must fail before any
	// provisioning when the descriptor's expect_revision pin mismatches
	// (§1.4) or preconditions (checkout, vendor/, tools) are unmet.
	Start(ctx context.Context, cfg TargetConfig) (*Target, error)
	// Provision creates one case-scoped scenario inside the disposable
	// target and returns the server-assigned identifiers (§2.1).
	Provision(ctx context.Context, t *Target, s ScenarioSpec) (*Manifest, error)
	// Mutate applies an admin-layer test-state change mid-case (§2.5).
	// Same boundary rules as Provision: admin channel only, never /api/*.
	Mutate(ctx context.Context, t *Target, m *Manifest, op Mutation) error
	// Stop tears down everything Start created. Idempotent; never touches
	// state the adapter did not create.
	Stop(ctx context.Context, t *Target) error
}

// CapabilityReporter is an optional adapter interface (§2.3). Cases declare
// required capabilities; a target lacking one records a skip with reason —
// never a silent pass.
type CapabilityReporter interface {
	Capabilities() []string
}

// TargetConfig is the resolved descriptor handed to Adapter.Start. Fields
// marked runner-injected are populated by the suite runner, not the
// descriptor file.
type TargetConfig struct {
	// Schema is the descriptor schema id ("wip-conformance/target/v1").
	Schema string `yaml:"schema" json:"schema"`
	// Name is the descriptor name.
	Name string `yaml:"name" json:"name"`
	// Adapter selects the adapter implementation.
	Adapter string `yaml:"adapter" json:"adapter"`
	// Harness selects the observation layer (§1.5). Only "api" exists.
	Harness string `yaml:"harness" json:"harness"`
	// AllowRemote permits non-loopback origins (§3.3). Default false.
	AllowRemote bool `yaml:"allow_remote" json:"allow_remote"`
	// AdapterConfig is the descriptor's adapter_config section, decoded
	// into the adapter's own typed configuration by the adapter.
	AdapterConfig map[string]any `yaml:"adapter_config" json:"-"`

	// RunID is runner-injected: the run identifier shared by the evidence
	// directory name and adapter-side disposable resources (§3.1).
	RunID string `yaml:"-" json:"-"`
	// RunDir is runner-injected: the evidence run directory. Adapters may
	// write lifecycle logs (adapter.log, §5.1) here; the recorder
	// secret-scans everything under it (§5.4).
	RunDir string `yaml:"-" json:"-"`
}

// Target is a running disposable target (§2.1). Private carries
// adapter-owned handles (process, database name, temp dirs); only the
// adapter that created the Target may interpret it. Private is excluded
// from JSON — adapter internals never enter evidence (§5.4).
type Target struct {
	Name    string `json:"name"`
	Adapter string `json:"adapter"`
	// AdapterVersion is Adapter.Version(), recorded per §4.5/§5.2.
	AdapterVersion string `json:"adapter_version,omitempty"`
	// Origin is the loopback base URL, e.g. "http://127.0.0.1:43210".
	Origin string `json:"origin"`
	RunID  string `json:"run_id"`
	// Revision captures tested-revision evidence (§1.4).
	Revision Revision `json:"revision"`
	// AllowRemote mirrors the descriptor flag; recorded in evidence when
	// a non-loopback target was explicitly opted into (§3.3).
	AllowRemote bool `json:"allow_remote"`
	// Private holds adapter-private handles. Opaque to the runner.
	Private any `json:"-"`
}

// Revision is the tested-revision/runtime capture written to run.json
// (§1.4, §5.2).
type Revision struct {
	VCSRevision   string            `json:"vcs_revision"`
	VCSDirty      []string          `json:"vcs_dirty"`
	RevisionMatch bool              `json:"revision_match"`
	Runtime       map[string]string `json:"runtime"`
	Extras        map[string]string `json:"extras,omitempty"`
}

// ---------------------------------------------------------------------------
// Provisioning model (§2.1, §2.4, §2.5)
// ---------------------------------------------------------------------------

// ScenarioSpec declares the state one case needs provisioned. Accounts get
// runner-derived unique emails and passwords (§1.3, §4.3); the adapter sees
// concrete values inside the provisioning request only.
type ScenarioSpec struct {
	CaseID   string        `json:"case_id"`
	Accounts []AccountSpec `json:"accounts"`
	Orgs     []OrgSpec     `json:"orgs"`
	Repos    []RepoSpec    `json:"repos"`
	// FeedRows seeds repo_changes rows directly, keyed by repo ref (§2.4).
	// Used ONLY where a case is download/isolation-focused.
	FeedRows  map[string]int `json:"feed_rows,omitempty"`
	BlobSeeds []BlobSeed     `json:"blob_seeds,omitempty"`
}

// AccountSpec is one provisioned account. Role is the manifest role-ref
// cases use to address it ("owner", "member", "outsider", ...). Password is
// a secret: it travels inside the provisioning request and runner memory
// only — it MUST never appear in evidence (§1.3, §5.4).
type AccountSpec struct {
	Role     string `json:"role"`
	Email    string `json:"email,omitempty"`
	Password string `json:"password,omitempty"`
	Name     string `json:"name,omitempty"`
}

// OrgSpec declares an organization. Kind is "personal" or "shared".
// Personal orgs are normally implicit (account create provisions one,
// profile §2); declaring Kind "personal" binds the spec to an account's
// auto-provisioned org. Members reference account role-refs.
type OrgSpec struct {
	Ref     string          `json:"ref"`
	Kind    string          `json:"kind"` // "personal" | "shared"
	Name    string          `json:"name,omitempty"`
	Slug    string          `json:"slug,omitempty"`
	Members []OrgMemberSpec `json:"members"`
}

// OrgMemberSpec binds an account role-ref to an org role.
type OrgMemberSpec struct {
	Account string `json:"account"` // account role-ref
	Role    string `json:"role"`    // "owner" | "member"
}

// RepoSpec declares a repo. Org is the role-ref of the owning org (a shared
// OrgSpec.Ref, or an account role-ref for that account's personal org).
// Slug empty → adapter generates a unique one.
//
// ViaAPI is bookkeeping ONLY (§2.1): it declares that the CASE will create
// this repo through the API under test. The adapter MUST NOT create it; no
// manifest ID exists until the case captures the server-minted one.
type RepoSpec struct {
	Ref    string `json:"ref"`
	Org    string `json:"org"`
	Name   string `json:"name,omitempty"`
	Slug   string `json:"slug,omitempty"`
	ViaAPI bool   `json:"via_api,omitempty"`
}

// SeedVariant selects the stored-object state a BlobSeed produces (§2.4).
type SeedVariant string

const (
	// SeedValid writes matching row + object (legitimate stored state the
	// PUT path did not produce).
	SeedValid SeedVariant = "valid"
	// SeedMissingObject writes the row with no stored bytes → GET 404.
	SeedMissingObject SeedVariant = "missing_object"
	// SeedWrongBytes writes bytes that do not hash to the claimed digest.
	SeedWrongBytes SeedVariant = "wrong_bytes"
	// SeedOversized writes an object larger than the declared byte_length.
	SeedOversized SeedVariant = "oversized"
	// SeedShort writes an object smaller than the declared byte_length.
	SeedShort SeedVariant = "short"
)

// BlobSeed expresses a stored-object state the PUT path cannot produce —
// required by corruption/repair cases (§2.4). Seeds bypass PUT verification
// on purpose: they model corruption the server must detect on GET.
//
// Digest is the 64-hex sha256 the repo_blobs row claims. For SeedValid it
// may be left empty: the adapter generates deterministic content, claims
// its real sha256, and reports the realized digest in the manifest (the
// case reads it from there for the GET path). For the corrupted variants a
// caller-supplied Digest is the false claim; empty means "claim the honest
// digest of the intended content".
type BlobSeed struct {
	RepoRole string      `json:"repo_role"` // manifest repo ref of the owning repo
	Digest   string      `json:"digest,omitempty"`
	Variant  SeedVariant `json:"variant"`
	ByteLen  int64       `json:"byte_len"`
}

// Manifest is the adapter's answer to Provision: server-assigned
// identifiers only, keyed by the scenario's role-refs. It NEVER contains
// passwords or tokens — those live in a parallel in-memory structure the
// evidence recorder never serializes (§2.1, §5.4).
type Manifest struct {
	// Origin marks how the state was created. Adapter-provisioned state is
	// "adapter"; repos a case created via the API are recorded "api" so
	// evidence distinguishes seeded from API-created state (§2.2 rule 3).
	Origin   string                  `json:"origin"`
	Accounts map[string]AccountEntry `json:"accounts"`
	Orgs     map[string]OrgEntry     `json:"orgs"`
	Repos    map[string]RepoEntry    `json:"repos"`
	Seeds    []SeedEntry             `json:"seeds,omitempty"`
}

// AccountEntry is one provisioned account's server-assigned identity.
type AccountEntry struct {
	Role          string `json:"role"`
	UserID        int64  `json:"user_id"`
	Email         string `json:"email"`
	PersonalOrgID string `json:"personal_org_id"`
}

// OrgEntry is one provisioned organization's identity and membership.
type OrgEntry struct {
	Ref     string            `json:"ref"`
	ID      string            `json:"id"`
	Kind    string            `json:"kind"`
	Members map[string]string `json:"members"` // account role-ref → org role
}

// RepoEntry is one provisioned (or API-pending) repo's identity.
type RepoEntry struct {
	Ref    string `json:"ref"`
	ID     string `json:"id,omitempty"` // empty until an API-created repo is captured
	Org    string `json:"org"`          // org role-ref
	Slug   string `json:"slug,omitempty"`
	Origin string `json:"origin"` // "adapter" | "api"
}

// SeedEntry records an adapter-seeded row/object so evidence can cite the
// realized digest/length (§2.4: "their digests recorded in manifest_ids").
type SeedEntry struct {
	Kind           string `json:"kind"` // "feed_rows" | "blob_seed"
	Repo           string `json:"repo"` // repo role-ref
	Count          int    `json:"count,omitempty"`
	Digest         string `json:"digest,omitempty"`
	ByteLength     int64  `json:"byte_length,omitempty"`
	InstallationID string `json:"installation_id,omitempty"`
}

// ---------------------------------------------------------------------------
// Mutation model (§2.5)
// ---------------------------------------------------------------------------

// MutationKind enumerates the admin-layer test-state operations (§2.5).
// This set is the ceiling — extend by review only.
type MutationKind string

const (
	// MutateRevokeMembership removes an account's membership in an org.
	MutateRevokeMembership MutationKind = "revoke_membership"
	// MutateRestoreMembership restores a previously revoked membership
	// (re-attaches with the manifest-recorded org role).
	MutateRestoreMembership MutationKind = "restore_membership"
	// MutateRevokeOrigin sets revoked_at on a repo_origins row: that
	// origin's uploads fail while feed reads continue (profile §11.6).
	MutateRevokeOrigin MutationKind = "revoke_origin"
	// MutateRestoreOrigin clears the revocation marker so the client's next
	// idempotent POST /origins succeeds again (profile §11.6).
	MutateRestoreOrigin MutationKind = "restore_origin"
	// MutateResetPassword updates the account's password hash (admin-layer
	// credential reset; identity/access untouched).
	MutateResetPassword MutationKind = "reset_password"
)

// Mutation identifies an admin-layer test-state change. Which fields are
// meaningful depends on Kind:
//
//	revoke_membership / restore_membership: Account + Org
//	revoke_origin / restore_origin:         Repo + Origin (installation_id)
//	reset_password:                        Account (+ Password)
//
// Account/Org/Repo are manifest role-refs resolved by the adapter through
// the Manifest. Password is a secret — runner memory and the provisioning
// channel only, never evidence.
type Mutation struct {
	Kind     MutationKind `json:"kind"`
	Account  string       `json:"account,omitempty"`
	Org      string       `json:"org,omitempty"`
	Repo     string       `json:"repo,omitempty"`
	Origin   string       `json:"origin,omitempty"`   // installation_id for origin ops
	Password string       `json:"password,omitempty"` // secret for reset_password
}

// MutationPayload is the concrete, ID-resolved form adapters send to their
// admin channel (e.g. provision.php mutate mode). The Go adapter resolves
// role-refs through the Manifest before invoking it.
type MutationPayload struct {
	Kind           MutationKind `json:"kind"`
	UserID         int64        `json:"user_id,omitempty"`
	OrgID          string       `json:"org_id,omitempty"`
	Role           string       `json:"role,omitempty"`
	RepoID         string       `json:"repo_id,omitempty"`
	InstallationID string       `json:"installation_id,omitempty"`
	Password       string       `json:"password,omitempty"`
}

// MarshalJSON keeps Password out of any accidental serialization: Mutation
// is an in-memory command, never an evidence artifact. The provisioning
// channel receives MutationPayload, which does carry the secret by design.
func (m Mutation) MarshalJSON() ([]byte, error) {
	type plain Mutation
	p := plain(m)
	p.Password = ""
	return json.Marshal(p)
}
