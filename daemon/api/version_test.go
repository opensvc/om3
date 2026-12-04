package api

import (
	"testing"
)

// The version the nodes publish is the info.version of the spec they serve.
func TestVersion(t *testing.T) {
	spec, err := GetSwagger()
	if err != nil {
		t.Fatal(err)
	}
	if spec.Info.Version == "" {
		t.Fatal("the spec has no info.version")
	}
	if got := Version(); got != spec.Info.Version {
		t.Fatalf("Version() = %q, want %q", got, spec.Info.Version)
	}
}
