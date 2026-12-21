package buildinfo

import "testing"

func TestOverrides(t *testing.T) {
	t.Setenv("DEEPSIGHT_VERSION", "v9.9.9")
	t.Setenv("DEEPSIGHT_COMMIT", "abcdef1234567")
	t.Setenv("DEEPSIGHT_ENV", "")
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "service.name=deepsight,deployment.environment.name=uat")
	b := Current()
	if b.Version != "v9.9.9" || b.CommitShort != "abcdef1" || b.Environment != "uat" {
		t.Fatalf("info = %+v", b)
	}
	if m := pseudoVersionCommit.FindStringSubmatch("v0.0.0-20261128173050-192ed7b74297"); m == nil || m[1] != "192ed7b74297" {
		t.Fatalf("pseudo-version: %v", m)
	}
}
