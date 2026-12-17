//go:build !axon_core && !axon_no_s3 && !axon_no_oss && !axon_no_cos && !axon_no_obs && !axon_no_kodo

package filesystem

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/yekern/axon/config"
)

// Real cloud storage integration tests are environment-gated. S3/MinIO is the
// bundled required target; OSS/COS/OBS/Kodo run only when their AXON_TEST_*
// credentials are supplied. Without env vars each subtest skips with an explicit
// reason. No mock or skipped result is counted as a real provider roundtrip.

func cloudIntegrationDisk(t *testing.T, provider string) (config.StorageDisk, bool) {
	t.Helper()
	prefix := "AXON_TEST_" + strings.ToUpper(provider) + "_"
	get := func(name string) string { return strings.TrimSpace(os.Getenv(prefix + name)) }
	anySet := false
	for _, name := range []string{"ENDPOINT", "BUCKET", "ACCESS_KEY", "SECRET_KEY", "SECRET_ID", "REGION", "DOMAIN", "USE_SSL"} {
		if get(name) != "" {
			anySet = true
			break
		}
	}
	if !anySet {
		return config.StorageDisk{}, false
	}
	bucket := get("BUCKET")
	ak := get("ACCESS_KEY")
	if ak == "" {
		ak = get("SECRET_ID")
	}
	sk := get("SECRET_KEY")
	region := get("REGION")
	endpoint := get("ENDPOINT")
	domain := get("DOMAIN")
	useSSL := true
	if raw := get("USE_SSL"); raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			t.Fatalf("%sUSE_SSL=%q: %v", prefix, raw, err)
		}
		useSSL = v
	}
	require := func(name, value string) {
		if value == "" {
			t.Fatalf("%s%s is required when any AXON_TEST_* cloud variable is set", prefix, name)
		}
	}

	disk := config.StorageDisk{
		Driver:    provider,
		Endpoint:  endpoint,
		Bucket:    bucket,
		Region:    region,
		AccessKey: ak,
		SecretKey: sk,
		Domain:    domain,
		UseSSL:    useSSL,
		ACL:       get("ACL"),
	}
	switch provider {
	case "s3":
		require("ENDPOINT", endpoint)
		require("BUCKET", bucket)
		require("ACCESS_KEY", ak)
		require("SECRET_KEY", sk)
	case "oss":
		// OSS cloud requires endpoint/host; local MinIO-like tests use S3.
		require("ENDPOINT", endpoint)
		require("BUCKET", bucket)
		require("ACCESS_KEY", ak)
		require("SECRET_KEY", sk)
		if disk.UseSSL == false && get("USE_SSL") == "" {
			disk.UseSSL = false
		}
	case "cos":
		require("REGION", region)
		require("BUCKET", bucket)
		require("ACCESS_KEY", ak)
		require("SECRET_KEY", sk)
	case "obs":
		require("ENDPOINT", endpoint)
		require("BUCKET", bucket)
		require("ACCESS_KEY", ak)
		require("SECRET_KEY", sk)
	case "kodo":
		require("BUCKET", bucket)
		require("ACCESS_KEY", ak)
		require("SECRET_KEY", sk)
		require("DOMAIN", domain)
	default:
		t.Fatalf("unknown provider %q", provider)
	}
	return disk, true
}

func TestCloudStorageIntegration(t *testing.T) {
	for _, provider := range []string{"s3", "oss", "cos", "obs", "kodo"} {
		provider := provider
		t.Run(provider, func(t *testing.T) {
			disk, configured := cloudIntegrationDisk(t, provider)
			if !configured {
				t.Skipf("real %s storage integration skipped: AXON_TEST_%s_* environment is not set (run scripts/storage-integration.sh for bundled S3 SeaweedFS)",
					strings.ToUpper(provider), strings.ToUpper(provider))
			}
			fs, err := New(config.StorageConfig{
				Default: "main",
				Disks:   map[string]config.StorageDisk{"main": disk},
			}, "")
			if err != nil {
				t.Fatalf("configured %s storage failed to build: %v", provider, err)
			}
			runCloudStorageIntegration(t, fs.Default(), provider)
		})
	}
}

func runCloudStorageIntegration(t *testing.T, st Storage, provider string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	caps, _ := DriverCapabilities(provider)
	prefix := fmt.Sprintf("axon-it/%s/%d/", provider, time.Now().UnixNano())
	key := prefix + "object.txt"
	keys := []string{key, prefix + "copy.txt", prefix + "moved.txt", prefix + "large.bin"}
	t.Cleanup(func() {
		for _, k := range keys {
			_ = st.Delete(context.Background(), k)
		}
	})

	// Small object roundtrip: content type, checksum, stat/etag, list/copy/move.
	payload := []byte("axon real storage integration " + provider + " " + time.Now().Format(time.RFC3339Nano))
	sum := sha256.Sum256(payload)
	if err := st.Put(ctx, key, bytes.NewReader(payload), int64(len(payload)),
		WithContentType("text/plain; charset=utf-8"),
		WithChecksum("sha256:"+hex.EncodeToString(sum[:]))); err != nil {
		t.Fatalf("%s Put small: %v", provider, err)
	}
	info, err := st.Stat(ctx, key)
	if err != nil {
		t.Fatalf("%s Stat: %v", provider, err)
	}
	if info.Size != int64(len(payload)) {
		t.Fatalf("%s Stat size = %d, want %d", provider, info.Size, len(payload))
	}
	if info.ContentType != "" && !strings.Contains(strings.ToLower(info.ContentType), "text/plain") {
		t.Fatalf("%s Stat content_type = %q", provider, info.ContentType)
	}
	if ok, err := st.Exists(ctx, key); err != nil || !ok {
		t.Fatalf("%s Exists = %v, %v", provider, ok, err)
	}
	got, err := st.Get(ctx, key)
	if err != nil {
		t.Fatalf("%s Get: %v", provider, err)
	}
	body, readErr := io.ReadAll(got)
	_ = got.Close()
	if readErr != nil || !bytes.Equal(body, payload) {
		t.Fatalf("%s Get content mismatch/err = %d bytes, %v", provider, len(body), readErr)
	}
	if err := st.Copy(ctx, key, prefix+"copy.txt"); err != nil {
		t.Fatalf("%s Copy: %v", provider, err)
	}
	if err := st.Move(ctx, prefix+"copy.txt", prefix+"moved.txt"); err != nil {
		t.Fatalf("%s Move: %v", provider, err)
	}
	if ok, err := st.Exists(ctx, prefix+"moved.txt"); err != nil || !ok {
		t.Fatalf("%s moved Exists = %v, %v", provider, ok, err)
	}
	list, err := st.List(ctx, prefix, 100)
	if err != nil {
		t.Fatalf("%s List: %v", provider, err)
	}
	found := false
	for _, item := range list {
		if item.Key == prefix+"moved.txt" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("%s List missing moved object: %+v", provider, list)
	}
	// Unsupported option boundaries must be explicit before/without silently
	// accepting an option the provider cannot honor.
	if !caps.ACL {
		if err := st.Put(ctx, prefix+"acl.txt", strings.NewReader("x"), 1, WithACL("private")); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("%s ACL unsupported err = %v", provider, err)
		}
	}
	if !caps.Encryption {
		if err := st.Put(ctx, prefix+"sse.txt", strings.NewReader("x"), 1, WithEncryption("AES256")); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("%s encryption unsupported err = %v", provider, err)
		}
	} else if err := st.Put(ctx, prefix+"sse-bad.txt", strings.NewReader("x"), 1, WithEncryption("KMS")); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("%s unsupported encryption mode err = %v", provider, err)
	}

	// Large streaming/multipart path. All current cloud drivers support the
	// unified 16 MiB threshold and unknown-length streaming.
	if caps.Multipart {
		large := bytes.Repeat([]byte("axon-cloud-multipart-"), int((CloudMultipartThreshold/20)+4096))
		largeSum := sha256.Sum256(large)
		if err := st.Put(ctx, prefix+"large.bin", bytes.NewReader(large), int64(len(large)),
			WithContentType("application/octet-stream"),
			WithChecksum("sha256:"+hex.EncodeToString(largeSum[:]))); err != nil {
			t.Fatalf("%s Put multipart (%d bytes): %v", provider, len(large), err)
		}
		li, err := st.Stat(ctx, prefix+"large.bin")
		if err != nil || li.Size != int64(len(large)) {
			t.Fatalf("%s multipart Stat = %+v, %v", provider, li, err)
		}
		lr, err := st.Get(ctx, prefix+"large.bin")
		if err != nil {
			t.Fatalf("%s multipart Get: %v", provider, err)
		}
		h := sha256.New()
		n, copyErr := io.Copy(h, lr)
		_ = lr.Close()
		if copyErr != nil || n != int64(len(large)) || !bytes.Equal(h.Sum(nil), largeSum[:]) {
			t.Fatalf("%s multipart content mismatch len=%d err=%v", provider, n, copyErr)
		}
	} else if err := st.Put(ctx, prefix+"large.bin", io.LimitReader(strings.NewReader("x"), 1), CloudMultipartThreshold+1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("%s oversized multipart rejection err = %v", provider, err)
	}

	// Cleanup explicit objects and verify absence.
	for _, k := range []string{key, prefix + "moved.txt", prefix + "large.bin"} {
		if err := st.Delete(ctx, k); err != nil {
			t.Fatalf("%s Delete(%s): %v", provider, k, err)
		}
	}
	if ok, err := st.Exists(ctx, key); err != nil || ok {
		t.Fatalf("%s Exists after Delete = %v, %v", provider, ok, err)
	}
}
