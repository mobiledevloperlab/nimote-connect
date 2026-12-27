package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/internal/githubworkflow"
	"github.com/mobiledevloperlab/nimotehost/pkg/hostapp"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "connect-preflight" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		err := checkConnectUpgrade(ctx, os.Stdout)
		cancel()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	hostapp.Main(githubworkflow.Extension())
}
