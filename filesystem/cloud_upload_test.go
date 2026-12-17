//go:build !axon_core && !axon_no_s3 && !axon_no_oss && !axon_no_cos && !axon_no_obs && !axon_no_kodo

package filesystem

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/qiniu/go-sdk/v7/auth"
	"github.com/qiniu/go-sdk/v7/storage"

	"github.com/yekern/axon/config"
)

func TestCloudCapabilityMatrix(t *testing.T) {
	cases := map[string]Capabilities{
		"s3":   {Driver: "s3", ACL: false, Encryption: true, Multipart: true, Streaming: true, Checksum: true},
		"oss":  {Driver: "oss", ACL: true, Encryption: true, Multipart: true, Streaming: true, Checksum: true},
		"cos":  {Driver: "cos", ACL: true, Encryption: true, Multipart: true, Streaming: true, Checksum: true},
		"obs":  {Driver: "obs", ACL: true, Encryption: false, Multipart: true, Streaming: true, Checksum: true},
		"kodo": {Driver: "kodo", ACL: false, Encryption: false, Multipart: true, Streaming: true, Checksum: true},
	}
	for name, want := range cases {
		got, ok := DriverCapabilities(name)
		if !ok || got != want {
			t.Fatalf("DriverCapabilities(%q) = %+v, %v; want %+v", name, got, ok, want)
		}
	}
	if _, ok := DriverCapabilities("unknown"); ok {
		t.Fatal("unknown driver should not have capabilities")
	}
}

func TestPrepareCloudPutValidationAndOptions(t *testing.T) {
	ctx := context.Background()
	ossCaps, _ := DriverCapabilities("oss")
	cosCaps, _ := DriverCapabilities("cos")
	s3Caps, _ := DriverCapabilities("s3")
	obsCaps, _ := DriverCapabilities("obs")
	kodoCaps, _ := DriverCapabilities("kodo")

	if _, err := prepareCloudPut(ctx, "", strings.NewReader("x"), 1, nil, "", ossCaps); !errors.Is(err, ErrInvalidUpload) {
		t.Fatalf("empty key err=%v", err)
	}
	if _, err := prepareCloudPut(ctx, "k", nil, 1, nil, "", ossCaps); !errors.Is(err, ErrInvalidUpload) {
		t.Fatalf("nil reader err=%v", err)
	}
	if _, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), -2, nil, "", ossCaps); !errors.Is(err, ErrInvalidUpload) {
		t.Fatalf("size -2 err=%v", err)
	}
	if plan, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), -1, nil, "", kodoCaps); err != nil || !plan.Multipart {
		t.Fatalf("kodo unknown size streaming plan=%+v err=%v", plan, err)
	}
	if plan, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), CloudMultipartThreshold+1, nil, "", kodoCaps); err != nil || !plan.Multipart {
		t.Fatalf("kodo multipart plan=%+v err=%v", plan, err)
	}
	if plan, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), CloudMultipartThreshold, nil, "", kodoCaps); err != nil || plan.Multipart {
		t.Fatalf("kodo threshold plan=%+v err=%v", plan, err)
	}
	if _, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), 1, []PutOption{WithContentType("text/plain\r\nX: y")}, "", ossCaps); !errors.Is(err, ErrInvalidUpload) {
		t.Fatalf("invalid content-type err=%v", err)
	}
	if _, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), 1, []PutOption{WithContentType("not-a-media-type")}, "", ossCaps); !errors.Is(err, ErrInvalidUpload) {
		t.Fatalf("malformed content-type err=%v", err)
	}
	if _, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), 1, []PutOption{WithACL("private")}, "", s3Caps); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("s3 ACL err=%v", err)
	}
	if _, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), 1, []PutOption{WithACL("private")}, "", kodoCaps); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("kodo ACL err=%v", err)
	}
	plan, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), 1, []PutOption{WithACL("private"), WithContentType("image/png"), WithEncryption("aes256")}, "default", ossCaps)
	if err != nil || plan.ACL != "private" || plan.ContentType != "image/png" || plan.Encryption != "AES256" {
		t.Fatalf("oss options plan=%+v err=%v", plan, err)
	}
	plan, err = prepareCloudPut(ctx, "k", strings.NewReader("x"), 1, nil, "disk-acl", cosCaps)
	if err != nil || plan.ACL != "disk-acl" {
		t.Fatalf("default ACL plan=%+v err=%v", plan, err)
	}
	if _, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), 1, []PutOption{WithEncryption("KMS")}, "", s3Caps); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported encryption mode err=%v", err)
	}
	if _, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), 1, []PutOption{WithEncryption("AES256")}, "", obsCaps); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("obs encryption err=%v", err)
	}
	// Multipart threshold boundary and streaming.
	if p, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), CloudMultipartThreshold, nil, "", ossCaps); err != nil || p.Multipart {
		t.Fatalf("size=threshold should be single PUT: %+v %v", p, err)
	}
	if p, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), CloudMultipartThreshold+1, nil, "", obsCaps); err != nil || !p.Multipart {
		t.Fatalf("size>threshold should be multipart: %+v %v", p, err)
	}
	if p, err := prepareCloudPut(ctx, "k", strings.NewReader("x"), -1, nil, "", s3Caps); err != nil || !p.Multipart {
		t.Fatalf("unknown size should be streaming multipart: %+v %v", p, err)
	}

	// Checksum parsing (hex/base64, invalid malformed/algorithm).
	sum := md5.Sum([]byte("hello"))
	for _, spec := range []string{"md5:" + hex.EncodeToString(sum[:]), "md5:" + base64.StdEncoding.EncodeToString(sum[:])} {
		if p, err := prepareCloudPut(ctx, "k", strings.NewReader("hello"), 5, []PutOption{WithChecksum(spec)}, "", s3Caps); err != nil || p.Checksum != spec {
			t.Fatalf("valid checksum %q rejected: %+v %v", spec, p, err)
		}
	}
	if _, err := prepareCloudPut(ctx, "k", strings.NewReader("hello"), 5, []PutOption{WithChecksum("crc32:abcd")}, "", s3Caps); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("unsupported checksum algo err=%v", err)
	}
	if _, err := prepareCloudPut(ctx, "k", strings.NewReader("hello"), 5, []PutOption{WithChecksum("md5:nothex")}, "", s3Caps); !errors.Is(err, ErrInvalidUpload) {
		t.Fatalf("invalid checksum err=%v", err)
	}
}

func TestUploadReaderSizeChecksumAndCancellation(t *testing.T) {
	ctx := context.Background()
	md5Spec, err := parseUploadChecksum("md5:" + fmt.Sprintf("%x", md5.Sum([]byte("hello"))))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(newUploadReader(ctx, strings.NewReader("hello"), 5, md5Spec))
	if err != nil || string(got) != "hello" {
		t.Fatalf("exact reader = %q, %v", got, err)
	}
	if _, err := io.ReadAll(newUploadReader(ctx, strings.NewReader("hi"), 5, nil)); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("short reader err=%v, want ErrSizeMismatch", err)
	}
	if _, err := io.ReadAll(newUploadReader(ctx, strings.NewReader("hello!"), 5, nil)); !errors.Is(err, ErrSizeMismatch) {
		t.Fatalf("long reader err=%v, want ErrSizeMismatch", err)
	}
	badSpec, _ := parseUploadChecksum("md5:" + fmt.Sprintf("%x", md5.Sum([]byte("other"))))
	if _, err := io.ReadAll(newUploadReader(ctx, strings.NewReader("hello"), 5, badSpec)); !errors.Is(err, ErrChecksumMismatch) {
		t.Fatalf("checksum mismatch err=%v", err)
	}
	sha := sha256.Sum256([]byte("hello"))
	shaSpec, _ := parseUploadChecksum("sha256:" + base64.StdEncoding.EncodeToString(sha[:]))
	if got, err := io.ReadAll(newUploadReader(ctx, strings.NewReader("hello"), -1, shaSpec)); err != nil || string(got) != "hello" {
		t.Fatalf("unknown-size checksum reader = %q, %v", got, err)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := io.ReadAll(newUploadReader(cancelCtx, strings.NewReader("hello"), 5, nil)); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled reader err=%v", err)
	}
}

type cancelAfterReader struct {
	data   []byte
	pos    int
	after  int
	cancel context.CancelFunc
}

func (r *cancelAfterReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := len(p)
	if n > len(r.data)-r.pos {
		n = len(r.data) - r.pos
	}
	if r.pos+n > r.after {
		n = r.after - r.pos
		if n <= 0 {
			return 0, context.Canceled
		}
	}
	copy(p, r.data[r.pos:r.pos+n])
	r.pos += n
	if r.pos >= r.after && r.cancel != nil {
		r.cancel()
	}
	return n, nil
}

func TestMultipartUploadStreamingRetryCancelCleanup(t *testing.T) {
	ctx := context.Background()
	payload := []byte("abcdefghijklmnopqrstuvwxyz")
	var uploaded bytes.Buffer
	partsSeen := 0
	attempts := 0
	completed := 0
	aborted := 0
	hooks := multipartHooks{
		Initiate: func(context.Context) (string, error) { return "upload-1", nil },
		UploadPart: func(_ context.Context, id string, number int, data []byte) (string, error) {
			if id != "upload-1" || number != partsSeen+1 {
				return "", fmt.Errorf("unexpected part %d id=%s", number, id)
			}
			attempts++
			if attempts == 1 {
				return "", errors.New("transient part failure")
			}
			uploaded.Write(data)
			partsSeen++
			return fmt.Sprintf("etag-%d", number), nil
		},
		Complete: func(_ context.Context, id string, parts []multipartPart) error {
			completed++
			if id != "upload-1" || len(parts) != 3 {
				t.Fatalf("complete id=%s parts=%+v", id, parts)
			}
			return nil
		},
		Abort: func(context.Context, string) error { aborted++; return nil },
	}
	if err := runMultipartUpload(ctx, bytes.NewReader(payload), -1, 10, hooks); err != nil {
		t.Fatalf("multipart retry: %v", err)
	}
	if uploaded.String() != string(payload) || partsSeen != 3 || completed != 1 || aborted != 0 {
		t.Fatalf("multipart result uploaded=%q parts=%d completed=%d aborted=%d", uploaded.String(), partsSeen, completed, aborted)
	}

	// Part always fails: retries bounded, aborts, never completes.
	attempts = 0
	completed, aborted = 0, 0
	failHooks := multipartHooks{
		Initiate: func(context.Context) (string, error) { return "upload-fail", nil },
		UploadPart: func(_ context.Context, _ string, number int, _ []byte) (string, error) {
			attempts++
			if number == 2 {
				return "", errors.New("permanent part failure")
			}
			return "ok", nil
		},
		Complete: func(context.Context, string, []multipartPart) error { completed++; return nil },
		Abort:    func(context.Context, string) error { aborted++; return nil },
	}
	err := runMultipartUpload(ctx, bytes.NewReader(payload), int64(len(payload)), 10, failHooks)
	if err == nil || attempts != 1+cloudPartMaxAttempts || completed != 0 || aborted != 1 {
		t.Fatalf("permanent failure err=%v attempts=%d completed=%d aborted=%d", err, attempts, completed, aborted)
	}

	// Checksum mismatch aborts and does not complete.
	completed, aborted = 0, 0
	badSum := md5.Sum([]byte("wrong"))
	badSpec, _ := parseUploadChecksum("md5:" + hex.EncodeToString(badSum[:]))
	badReader := newUploadReader(ctx, bytes.NewReader(payload), int64(len(payload)), badSpec)
	err = runMultipartUpload(ctx, badReader, int64(len(payload)), 10, multipartHooks{
		Initiate:   func(context.Context) (string, error) { return "upload-sum", nil },
		UploadPart: func(context.Context, string, int, []byte) (string, error) { return "ok", nil },
		Complete:   func(context.Context, string, []multipartPart) error { completed++; return nil },
		Abort:      func(context.Context, string) error { aborted++; return nil },
	})
	if !errors.Is(err, ErrChecksumMismatch) || completed != 0 || aborted != 1 {
		t.Fatalf("checksum failure err=%v completed=%d aborted=%d", err, completed, aborted)
	}

	// Cancellation during streaming aborts.
	completed, aborted = 0, 0
	cancelCtx, cancel := context.WithCancel(context.Background())
	cr := &cancelAfterReader{data: payload, after: 12, cancel: cancel}
	err = runMultipartUpload(cancelCtx, cr, int64(len(payload)), 10, multipartHooks{
		Initiate:   func(context.Context) (string, error) { return "upload-cancel", nil },
		UploadPart: func(context.Context, string, int, []byte) (string, error) { return "ok", nil },
		Complete:   func(context.Context, string, []multipartPart) error { completed++; return nil },
		Abort:      func(context.Context, string) error { aborted++; return nil },
	})
	if !errors.Is(err, context.Canceled) || completed != 0 || aborted != 1 {
		t.Fatalf("cancel failure err=%v completed=%d aborted=%d", err, completed, aborted)
	}

	// Size mismatch aborts before complete.
	completed, aborted = 0, 0
	err = runMultipartUpload(ctx, newUploadReader(ctx, bytes.NewReader([]byte("short")), 12, nil), 12, 4, multipartHooks{
		Initiate:   func(context.Context) (string, error) { return "upload-size", nil },
		UploadPart: func(context.Context, string, int, []byte) (string, error) { return "ok", nil },
		Complete:   func(context.Context, string, []multipartPart) error { completed++; return nil },
		Abort:      func(context.Context, string) error { aborted++; return nil },
	})
	if !errors.Is(err, ErrSizeMismatch) || completed != 0 || aborted != 1 {
		t.Fatalf("size failure err=%v completed=%d aborted=%d", err, completed, aborted)
	}
}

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
		WithContentType("application/octet-stream"),
		WithChecksum("sha256:"+hex.EncodeToString(sum[:]))); err != nil {
		t.Fatalf("kodo multipart: %v", err)
	}
	if fake.calls != 1 || fake.key != "large.bin" || len(fake.data) != len(large) || fake.mime != "application/octet-stream" {
		t.Fatalf("kodo multipart fake calls=%d key=%q len=%d mime=%q", fake.calls, fake.key, len(fake.data), fake.mime)
	}

	fake = &fakeKodoResume{}
	st.resume = fake
	payload := []byte("kodo-streamed")
	sum = sha256.Sum256(payload)
	if err := st.Put(ctx, "stream.bin", bytes.NewReader(payload), -1, WithChecksum("sha256:"+hex.EncodeToString(sum[:]))); err != nil {
		t.Fatalf("kodo streaming: %v", err)
	}
	if fake.calls != 1 || string(fake.data) != string(payload) {
		t.Fatalf("kodo streaming calls=%d data=%q", fake.calls, fake.data)
	}

	bad := sha256.Sum256([]byte("wrong"))
	if err := st.Put(ctx, "bad.bin", bytes.NewReader(payload), -1, WithChecksum("sha256:"+hex.EncodeToString(bad[:]))); !errors.Is(err, ErrChecksumMismatch) {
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

func TestCloudDriversCancelBeforeNetwork(t *testing.T) {
	builders := map[string]func() (Storage, error){
		"oss": func() (Storage, error) {
			return newOSS(config.StorageDisk{Driver: "oss", Bucket: "bucket", Endpoint: "oss.example.com", AccessKey: "AK", SecretKey: "SK"})
		},
		"cos": func() (Storage, error) {
			return newCOS(config.StorageDisk{Driver: "cos", Bucket: "bucket", Region: "ap-shanghai", AccessKey: "AK", SecretKey: "SK"})
		},
		"obs": func() (Storage, error) {
			return newOBS(config.StorageDisk{Driver: "obs", Bucket: "bucket", Endpoint: "obs.example.com", AccessKey: "AK", SecretKey: "SK"})
		},
		"kodo": func() (Storage, error) {
			return newKodo(config.StorageDisk{Driver: "kodo", Bucket: "bucket", AccessKey: "AK", SecretKey: "SK"})
		},
	}
	for name, build := range builders {
		t.Run(name, func(t *testing.T) {
			st, err := build()
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if err := st.Put(ctx, "k", strings.NewReader("x"), 1); !errors.Is(err, context.Canceled) {
				t.Fatalf("%s canceled Put err=%v", name, err)
			}
		})
	}
}

func TestCloudDriversRejectUnsupportedOptionsBeforeNetwork(t *testing.T) {
	ctx := context.Background()
	s3drv, err := newS3(config.StorageDisk{Driver: "s3", Endpoint: "127.0.0.1:9", Bucket: "b", AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s3drv.Put(ctx, "k", strings.NewReader("x"), 1, WithACL("private")); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("s3 ACL err=%v", err)
	}
	obsDrv, err := newOBS(config.StorageDisk{Driver: "obs", Bucket: "b", Endpoint: "obs.example.com", AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatal(err)
	}
	if err := obsDrv.Put(ctx, "k", strings.NewReader("x"), 1, WithEncryption("AES256")); !errors.Is(err, ErrUnsupported) || !strings.Contains(err.Error(), "bucket default encryption") {
		t.Fatalf("obs encryption err=%v", err)
	}
	kodoDrv, err := newKodo(config.StorageDisk{Driver: "kodo", Bucket: "b", AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatal(err)
	}
	if err := kodoDrv.Put(ctx, "k", strings.NewReader("x"), 1, WithACL("private")); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("kodo ACL err=%v", err)
	}
	if err := kodoDrv.Put(ctx, "k", strings.NewReader("x"), 1, WithEncryption("AES256")); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("kodo encryption err=%v", err)
	}
	ossDrv, err := newOSS(config.StorageDisk{Driver: "oss", Bucket: "bucket", Endpoint: "oss.example.com", AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatal(err)
	}
	if err := ossDrv.Put(ctx, "k", strings.NewReader("x"), 1, WithContentType("bad\r\nvalue")); !errors.Is(err, ErrInvalidUpload) {
		t.Fatalf("oss invalid content-type err=%v", err)
	}
	cosDrv, err := newCOS(config.StorageDisk{Driver: "cos", Bucket: "b", Region: "ap-shanghai", AccessKey: "AK", SecretKey: "SK"})
	if err != nil {
		t.Fatal(err)
	}
	if err := cosDrv.Put(ctx, "k", strings.NewReader("x"), 1, WithChecksum("md5:nope")); !errors.Is(err, ErrInvalidUpload) {
		t.Fatalf("cos bad checksum err=%v", err)
	}
}
