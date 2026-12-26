package main

import (
	"context"
	"fmt"
	"os"

	sklp "github.com/lalternativefabrique/sklp"
	"github.com/lalternativefabrique/sklp/internal/cli"
)

func licensesCommand() cli.Command {
	return cli.Command{
		Name:  "licenses",
		Short: "Print the license of sklet and the notices of the software it contains",
		Run: func(ctx context.Context, args cli.Args) int {
			if err := sklp.WriteLicenses(os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, "sklet licenses:", err)
				return 1
			}
			return 0
		},
	}
}
