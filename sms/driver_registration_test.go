//go:build !axon_core && !axon_no_sms_aliyun && !axon_no_sms_tencent && !axon_no_sms_huawei

package sms

import "testing"

func TestBuiltinDriverRegistration(t *testing.T) {
	names := map[string]bool{}
	for _, d := range defaultDrivers() {
		names[d.Name()] = true
	}
	for _, want := range []string{"log", "aliyun", "tencent", "huawei"} {
		if !names[want] {
			t.Fatalf("defaultDrivers missing %q: %v", want, names)
		}
	}
	for name, d := range map[string]Driver{
		"aliyun": AliyunDriver(), "tencent": TencentDriver(), "huawei": HuaweiDriver(),
	} {
		if d == nil || d.Name() != name {
			t.Fatalf("explicit constructor for %s = %v", name, d)
		}
	}
}
