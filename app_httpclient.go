package axon

import "github.com/yekern/axon/httpclient"

// HTTPClient returns the outbound HTTP client, or nil before bootstrap.
func (a *Application) HTTPClient() *httpclient.Client { return a.httpclient }

// SetHTTPClient stores the assembled outbound HTTP client.
func (a *Application) SetHTTPClient(c *httpclient.Client) error {
	return a.setNonCoreDependency("http client", func() { a.httpclient = c })
}
