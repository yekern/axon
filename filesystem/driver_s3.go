//go:build (!axon_core && !axon_no_s3) || axon_s3

package filesystem

import (
	"fmt"

	"github.com/yekern/axon/config"
	"github.com/yekern/axon/filesystem/drivers"
)

type s3 = drivers.S3Storage

// S3Driver returns the built-in S3-compatible driver for explicit registration
// through bootstrap.Options.FilesystemDrivers.
func S3Driver() Driver { return drivers.S3Driver() }

func newS3(d config.StorageDisk) (*s3, error) {
	s, err := S3Driver().Open(d, "")
	if err != nil {
		return nil, err
	}
	typed, ok := s.(*s3)
	if !ok {
		return nil, fmt.Errorf("filesystem: s3 driver returned unexpected type %T", s)
	}
	return typed, nil
}

func init() { registerBuiltin(S3Driver()) }
