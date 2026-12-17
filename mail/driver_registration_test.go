//go:build !axon_core && !axon_no_mail_aliyun && !axon_no_mail_tencent && !axon_no_mail_sendcloud

package mail

import "testing"

func TestBuiltinDriverRegistration(t *testing.T) {
	names := map[string]bool{}
	for _, d := range defaultDrivers() {
		names[d.Name()] = true
	}
	for _, want := range []string{"smtp", "log", "aliyun", "tencent", "sendcloud"} {
		if !names[want] {
			t.Fatalf("defaultDrivers missing %q: %v", want, names)
		}
	}
	for name, d := range map[string]Driver{
		"aliyun": AliyunDriver(), "tencent": TencentDriver(), "sendcloud": SendCloudDriver(),
	} {
		if d == nil || d.Name() != name {
			t.Fatalf("explicit constructor for %s = %v", name, d)
		}
	}
}
