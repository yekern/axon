package bootstrap_test

import (
	"reflect"
	"testing"

	"github.com/spf13/cobra"

	"github.com/yekern/axon"
	"github.com/yekern/axon/bootstrap"
	bootoptions "github.com/yekern/axon/bootstrap/options"
)

var (
	_ func(bootstrap.Options) (*axon.Application, error) = bootstrap.Bootstrap
	_ func(bootstrap.Options) error                      = bootstrap.Run
	_ func(bootstrap.Options) (*cobra.Command, error)    = bootstrap.NewRootCommand
	_ func(func())                                       = bootstrap.OnClose
	_ func(string, func() error)                         = bootstrap.RegisterProbe
	_ func()                                             = bootstrap.RunCloseHooks
	_ func() map[string]error                            = bootstrap.RunProbes
	_ bootoptions.Options                                = bootstrap.Options{}
)

func TestBootstrapOptionsAliasAndFacadeSignatures(t *testing.T) {
	canonical := bootoptions.Options{Name: "alias-check", Version: "1.2.3", ConfigPath: "config.toml"}
	var alias bootstrap.Options = canonical
	if alias.Name != "alias-check" || alias.Version != "1.2.3" || alias.ConfigPath != "config.toml" {
		t.Fatalf("alias value = %+v", alias)
	}
	back := bootoptions.Options(alias)
	if back.Name != canonical.Name {
		t.Fatalf("reverse alias value = %+v", back)
	}
	if reflect.TypeOf(bootstrap.Options{}) != reflect.TypeOf(bootoptions.Options{}) {
		t.Fatalf("bootstrap.Options is not an alias of bootstrap/options.Options: %v vs %v",
			reflect.TypeOf(bootstrap.Options{}), reflect.TypeOf(bootoptions.Options{}))
	}
}
