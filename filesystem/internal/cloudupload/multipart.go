package cloudupload

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"
)

type Part struct {
	Number int
	ETag   string
}

type Hooks struct {
	Initiate   func(ctx context.Context) (uploadID string, err error)
	UploadPart func(ctx context.Context, uploadID string, partNumber int, data []byte) (etag string, err error)
	Complete   func(ctx context.Context, uploadID string, parts []Part) error
	Abort      func(ctx context.Context, uploadID string) error
}

// PartMaxAttempts bounds per-part retries in RunMultipartUpload.
const PartMaxAttempts = 3

// RunMultipartUpload streams a reader in bounded parts, retries each part a
// bounded number of times, and aborts the remote multipart upload on any
// cancellation/read/checksum/size/complete failure.
func RunMultipartUpload(ctx context.Context, r io.Reader, size, partSize int64, hooks Hooks) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if hooks.Initiate == nil || hooks.UploadPart == nil || hooks.Complete == nil {
		return fmt.Errorf("%w: incomplete multipart hooks", ErrInvalidUpload)
	}
	if partSize <= 0 {
		partSize = CloudMultipartPartSize
	}
	uploadID, err := hooks.Initiate(ctx)
	if err != nil {
		return err
	}
	completed := false
	defer func() {
		if err != nil && !completed && hooks.Abort != nil {
			abortCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			if abortErr := hooks.Abort(abortCtx, uploadID); abortErr != nil {
				err = errors.Join(err, fmt.Errorf("filesystem: abort multipart: %w", abortErr))
			}
			cancel()
		}
	}()
	buf := make([]byte, partSize)
	var parts []Part
	uploaded := int64(0)
	for partNumber := 1; ; partNumber++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if partNumber > 10000 {
			return fmt.Errorf("%w: multipart upload exceeds 10000 parts", ErrInvalidUpload)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := io.ReadFull(r, buf)
		if readErr != nil && readErr != io.EOF && readErr != io.ErrUnexpectedEOF {
			return readErr
		}
		if n > 0 && size >= 0 && uploaded+int64(n) > size {
			return fmt.Errorf("%w: upload exceeds declared size %d", ErrSizeMismatch, size)
		}
		if n > 0 {
			var etag string
			var lastErr error
			for attempt := 1; attempt <= PartMaxAttempts; attempt++ {
				if err := ctx.Err(); err != nil {
					lastErr = err
					break
				}
				etag, lastErr = hooks.UploadPart(ctx, uploadID, partNumber, buf[:n])
				if lastErr == nil {
					break
				}
			}
			if lastErr != nil {
				return lastErr
			}
			parts = append(parts, Part{Number: partNumber, ETag: etag})
			uploaded += int64(n)
		}
		if readErr == io.EOF || readErr == io.ErrUnexpectedEOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if size >= 0 && uploaded != size {
		return fmt.Errorf("%w: streamed %d bytes, declared size %d", ErrSizeMismatch, uploaded, size)
	}
	if len(parts) == 0 {
		return fmt.Errorf("%w: multipart upload requires at least one byte", ErrInvalidUpload)
	}
	if err := hooks.Complete(ctx, uploadID, parts); err != nil {
		return err
	}
	completed = true
	return nil
}
