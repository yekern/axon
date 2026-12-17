package axon

import "github.com/yekern/axon/validate"

// Validator returns the struct validator, or nil before bootstrap.
func (a *Application) Validator() *validate.Validator { return a.validator }

// SetValidator stores the assembled validator.
func (a *Application) SetValidator(v *validate.Validator) error {
	return a.setNonCoreDependency("validator", func() { a.validator = v })
}
