package router

import (
	"github.com/yekern/axon/http"
	"github.com/yekern/axon/validate"
)

// BindAndValidate binds the request (JSON or form, selected by Content-Type
// via gin's ShouldBind) into obj and validates it with the framework Validator.
// On failure it writes the 422 envelope with localized field errors in data and
// returns false; on success it returns true.
func (c *Context) BindAndValidate(obj any) bool {
	if err := c.ShouldBind(obj); err != nil {
		c.Fail(http.ErrBadRequest)
		return false
	}
	v := c.validator()
	if v == nil {
		return true
	}
	errs := v.Struct(obj)
	if len(errs) == 0 {
		return true
	}
	c.FailWithData(http.ErrBadRequest, v.Translate(errs, c.Lang()))
	return false
}

func (c *Context) validator() *validate.Validator {
	if c.router == nil {
		return nil
	}
	return c.router.validator
}
