package runner

import (
	"strings"
	"testing"
)

const validDescriptor = `
schema: wip-conformance/target/v1
name: test-target
adapter: cloud
harness: api
allow_remote: false
adapter_config:
  cloud_path: /tmp/cloud
`

func TestParseTargetValid(t *testing.T) {
	cfg, err := ParseTarget([]byte(validDescriptor))
	if err != nil {
		t.Fatalf("ParseTarget: %v", err)
	}
	if cfg.Name != "test-target" || cfg.Adapter != "cloud" || cfg.Harness != "api" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
	if cfg.AdapterConfig["cloud_path"] != "/tmp/cloud" {
		t.Fatalf("adapter_config not decoded: %+v", cfg.AdapterConfig)
	}
}

func TestParseTargetRejectsBadSchema(t *testing.T) {
	bad := strings.Replace(validDescriptor, "wip-conformance/target/v1", "wip-conformance/target/v0", 1)
	if _, err := ParseTarget([]byte(bad)); err == nil {
		t.Fatalf("expected schema rejection")
	}
}

func TestParseTargetRejectsUnknownField(t *testing.T) {
	bad := validDescriptor + "bogus_field: true\n"
	if _, err := ParseTarget([]byte(bad)); err == nil {
		t.Fatalf("expected unknown-field rejection (§1.2 strict decode)")
	}
}

func TestParseTargetRejectsMissingName(t *testing.T) {
	bad := strings.Replace(validDescriptor, "name: test-target\n", "", 1)
	if _, err := ParseTarget([]byte(bad)); err == nil {
		t.Fatalf("expected missing-name rejection")
	}
}

func TestParseTargetRejectsBadHarness(t *testing.T) {
	bad := strings.Replace(validDescriptor, "harness: api", "harness: grpc", 1)
	if _, err := ParseTarget([]byte(bad)); err == nil {
		t.Fatalf("expected harness rejection")
	}
}
