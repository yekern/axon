package axon

import "github.com/yekern/axon/crypt"

// Cipher returns the application cipher, or nil before bootstrap.
func (a *Application) Cipher() *crypt.Cipher { return a.cipher }

// SetCipher stores the assembled cipher.
func (a *Application) SetCipher(c *crypt.Cipher) { a.cipher = c }
