package cloudupload

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash"
	"io"
)

// UploadReader enforces context cancellation, declared Content-Length and an
// optional streaming checksum without buffering the payload.
type UploadReader struct {
	ctx          context.Context
	r            io.Reader
	expectedSize int64
	count        int64
	check        *ChecksumSpec
	hash         hash.Hash
	sizeReached  bool
	eof          bool
	err          error
}

// NewUploadReader wraps r with streaming size/checksum/context validation.
func NewUploadReader(ctx context.Context, r io.Reader, size int64, check *ChecksumSpec) io.Reader {
	u := &UploadReader{ctx: ctx, r: r, expectedSize: size, check: check}
	if check != nil {
		u.hash = check.newHash()
	}
	return u
}

// ReaderError reports a sticky validation/cancellation error from an
// UploadReader without exposing its internals to SDK adapters.
func ReaderError(r io.Reader) error {
	if u, ok := r.(*UploadReader); ok {
		return u.err
	}
	return nil
}

func (u *UploadReader) Read(p []byte) (int, error) {
	if u.err != nil {
		return 0, u.err
	}
	if u.eof {
		return 0, io.EOF
	}
	if err := u.ctx.Err(); err != nil {
		u.err = err
		return 0, err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if u.sizeReached {
		var probe [1]byte
		n, err := u.r.Read(probe[:])
		if n > 0 {
			u.err = fmt.Errorf("%w: upload exceeds declared size %d", ErrSizeMismatch, u.expectedSize)
			return 0, u.err
		}
		if err == io.EOF {
			u.eof = true
			return 0, io.EOF
		}
		if err != nil {
			u.err = err
			return 0, err
		}
		return 0, nil
	}
	n, err := u.r.Read(p)
	if n > 0 {
		u.count += int64(n)
		if u.hash != nil {
			_, _ = u.hash.Write(p[:n])
		}
		if u.expectedSize >= 0 && u.count > u.expectedSize {
			u.err = fmt.Errorf("%w: read %d bytes, declared size %d", ErrSizeMismatch, u.count, u.expectedSize)
			return n, u.err
		}
	}
	if err != nil {
		if errors.Is(err, io.EOF) {
			if verr := u.verify(); verr != nil {
				u.err = verr
				return n, verr
			}
			u.eof = true
			return n, io.EOF
		}
		u.err = err
		return n, err
	}
	if u.expectedSize >= 0 && u.count == u.expectedSize {
		if verr := u.verifyChecksum(); verr != nil {
			u.err = verr
			return n, verr
		}
		u.sizeReached = true
	}
	return n, nil
}

func (u *UploadReader) verifyChecksum() error {
	if u.check == nil {
		return nil
	}
	got := u.hash.Sum(nil)
	if !bytes.Equal(got, u.check.expected) {
		return fmt.Errorf("%w: %s got %x want %x", ErrChecksumMismatch, u.check.kind, got, u.check.expected)
	}
	return nil
}

func (u *UploadReader) verify() error {
	if u.expectedSize >= 0 && u.count != u.expectedSize {
		return fmt.Errorf("%w: read %d bytes, declared size %d", ErrSizeMismatch, u.count, u.expectedSize)
	}
	return u.verifyChecksum()
}
