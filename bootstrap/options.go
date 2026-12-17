package bootstrap

import bootoptions "github.com/yekern/axon/bootstrap/options"

// Options is the public composition-root configuration. The definition lives
// in bootstrap/options so internal bootstrap packages can share it without
// importing the public bootstrap facade; the type alias preserves source
// compatibility for existing bootstrap.Options users.
type Options = bootoptions.Options
