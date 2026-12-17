package filesystem

import (
	"context"
	"io"

	"github.com/yekern/axon/filesystem/internal/cloudupload"
)

// Adapter aliases retained for in-package cloud drivers and regression tests;
// all upload validation/multipart logic lives in internal/cloudupload.
type (
	cloudPutPlan       = cloudupload.Plan
	uploadChecksumSpec = cloudupload.ChecksumSpec
	multipartPart      = cloudupload.Part
	multipartHooks     = cloudupload.Hooks
)

const cloudPartMaxAttempts = cloudupload.PartMaxAttempts

func prepareCloudPut(ctx context.Context, key string, r io.Reader, size int64, opts []PutOption, defaultACL string, caps Capabilities) (*cloudPutPlan, error) {
	return cloudupload.Prepare(ctx, key, r, size, opts, defaultACL, caps)
}

func parseUploadChecksum(spec string) (*uploadChecksumSpec, error) {
	return cloudupload.ParseChecksum(spec)
}

func newUploadReader(ctx context.Context, r io.Reader, size int64, check *uploadChecksumSpec) io.Reader {
	return cloudupload.NewUploadReader(ctx, r, size, check)
}

func runMultipartUpload(ctx context.Context, r io.Reader, size, partSize int64, hooks multipartHooks) error {
	return cloudupload.RunMultipartUpload(ctx, r, size, partSize, hooks)
}

func uploadReaderError(r io.Reader) error { return cloudupload.ReaderError(r) }
