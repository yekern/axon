//go:build (!axon_core && !axon_no_kodo) || axon_kodo

package drivers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/qiniu/go-sdk/v7/auth"
	"github.com/qiniu/go-sdk/v7/storage"

	"github.com/yekern/axon/filesystem/driver"
)

type fakeKodoResume struct {
	calls int
	key   string
	mime  string
	data  []byte
}

func (f *fakeKodoResume) PutWithoutSize(_ context.Context, _ interface{}, _, key string, r io.Reader, extra *storage.RputExtra) error {
	f.calls++
	f.key = key
	if extra != nil {
		f.mime = extra.MimeType
	}
	b, err := io.ReadAll(r)
	f.data = append(f.data, b...)
	return err
}

func TestKodoMultipartStreamingChecksumAndCancel(t *testing.T) {
	fake := &fakeKodoResume{}
	st := &kodoStorage{mac: auth.New("AK", "SK"), resume: fake, bucket: "b"}
	ctx := context.Background()
	large := bytes.Repeat([]byte("k"), int(CloudMultipartThreshold+1))
	sum := sha256.Sum256(large)
	if err := st.Put(ctx, "large.bin", bytes.NewReader(large), int64(len(large)),
		driver.WithContentType("application/octet-stream"),
		driver.WithChecksum("sha256:"+hex.EncodeToString(sum[:]))); err != nil {
		t.Fatalf("kodo multipart: %v", err)
	}
	if fake.calls != 1 || fake.key != "large.bin" || len(fake.data) != len(large) || fake.mime != "application/octet-stream" {
		t.Fatalf("kodo multipart fake calls=%d key=%q len=%d mime=%q", fake.calls, fake.key, len(fake.data), fake.mime)
	}

	fake = &fakeKodoResume{}
	st.resume = fake
	payload := []byte("kodo-streamed")
	sum = sha256.Sum256(payload)
	if err := st.Put(ctx, "stream.bin", bytes.NewReader(payload), -1, driver.WithChecksum("sha256:"+hex.EncodeToString(sum[:]))); err != nil {
		t.Fatalf("kodo streaming: %v", err)
	}
	if fake.calls != 1 || string(fake.data) != string(payload) {
		t.Fatalf("kodo streaming calls=%d data=%q", fake.calls, fake.data)
	}

	bad := sha256.Sum256([]byte("wrong"))
	if err := st.Put(ctx, "bad.bin", bytes.NewReader(payload), -1, driver.WithChecksum("sha256:"+hex.EncodeToString(bad[:]))); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("kodo checksum mismatch err=%v", err)
	}
	if err := st.Put(ctx, "short.bin", bytes.NewReader([]byte("abc")), CloudMultipartThreshold+1); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("kodo size mismatch err=%v", err)
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := st.Put(canceled, "cancel.bin", strings.NewReader("x"), -1); !errors.Is(err, context.Canceled) {
		t.Fatalf("kodo canceled err=%v", err)
	}
}
