package main

import (
	"fmt"
	"os"

	"github.com/yekern/axon/cmd/internal/axoncli"
)

func main() {
	if err := axoncli.Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
