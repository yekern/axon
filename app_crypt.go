package axon

import "github.com/yekern/axon/crypt"

// Cipher returns the application cipher, or nil before bootstrap.
func (a *Application) Cipher() *crypt.Cipher { return a.cipher }

// SetCipher stores the assembled cipher. Replacing it after providers disables
// the setter; components constructed earlier keep their original instance.
func (a *Application) SetCipher(c *crypt.Cipher) error {
	return a.setCoreDependency("cipher", func() {
		a.cipher = c
		if a.cryptScope != nil {
			scope := a.cryptScope
			scope.SetDefault(c)
			a.OnClose(func() { scope.SetDefault(nil) })
		}
	})
}
