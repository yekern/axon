//go:build !axon_core && !axon_no_s3 && !axon_no_oss && !axon_no_cos && !axon_no_obs && !axon_no_kodo

package filesystem

import "testing"

func TestBuiltinDriverRegistration(t *testing.T) {
	names := map[string]bool{}
	for _, d := range defaultDrivers() {
		names[d.Name()] = true
	}
	for _, want := range []string{"local", "s3", "oss", "cos", "obs", "kodo"} {
		if !names[want] {
			t.Fatalf("defaultDrivers missing %q: %v", want, names)
		}
	}
	for name, d := range map[string]Driver{
		"s3": S3Driver(), "oss": OSSDriver(), "cos": COSDriver(), "obs": OBSDriver(), "kodo": KodoDriver(),
	} {
		if d == nil || d.Name() != name {
			t.Fatalf("explicit constructor for %s = %v", name, d)
		}
	}
}
