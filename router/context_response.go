package router

import (
	nethttp "net/http"

	"go.uber.org/zap"

	"github.com/yekern/axon/http"
	"github.com/yekern/axon/logger"
)

// Success writes a 200 envelope with code 0. An optional *http.Pagination is
// folded into the envelope.
func (c *Context) Success(data any, pagination ...*http.Pagination) {
	resp := http.OK(data, c.RequestID())
	if len(pagination) > 0 {
		resp.Pagination = pagination[0]
	}
	c.JSON(nethttp.StatusOK, resp)
}

// Fail writes the error envelope with the mapped HTTP status (core §5).
func (c *Context) Fail(err *http.Error) {
	c.FailWithData(err, nil)
}

// FailWithData writes the error envelope with extra data (field errors etc.).
// The underlying err.Err is logged, never leaked to the client.
func (c *Context) FailWithData(err *http.Error, data any) {
	if err == nil {
		err = http.ErrInternal
	}
	if err.Err != nil {
		logger.WithContext(c.Request.Context()).Error("request failed",
			zap.Int("code", err.Code), zap.Error(err.Err))
	}
	resp := http.ErrorEnvelope(err, c.RequestID(), data)
	// Localize via MsgID; on a missing translation key c.T returns the key
	// itself, so fall back to Error.Message (core §5).
	if err.MsgID != "" && c.router.i18n != nil {
		if msg := c.T(err.MsgID); msg != err.MsgID {
			resp.Message = msg
		}
	}
	c.JSON(err.HTTPStatus(), resp)
}

// Paginate builds a pagination envelope with defaults: page ≥ 1, page_size
// default 20, capped at 100 (core §5.1).
func (c *Context) Paginate(page, pageSize int, total int64) *http.Pagination {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	return &http.Pagination{Total: total, Page: page, PageSize: pageSize}
}
