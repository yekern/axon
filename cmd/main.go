package main

import (
	"fmt"
	"os"

	"github.com/yekern/axon/bootstrap"
)

var version = "0.1.0"

func main() {
	root, err := bootstrap.NewRootCommand(bootstrap.Options{Name: "axon", Version: version})
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	root.AddCommand(newNewCmd(), newMakeCmd())
	if err := root.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
