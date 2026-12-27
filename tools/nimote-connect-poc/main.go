package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/mobiledevloperlab/nimote-connect/tools/nimote-connect-poc/internal/poc"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "nimote-connect-poc:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return usageError()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch args[0] {
	case "serve":
		if len(args) != 1 {
			return usageError()
		}
		return serve(ctx)
	case "forward":
		if len(args) != 2 {
			return usageError()
		}
		return forward(ctx, args[1])
	default:
		return usageError()
	}
}

func usageError() error {
	return errors.New("usage: nimote-connect-poc serve | nimote-connect-poc forward <tailcat-address>")
}

func serve(ctx context.Context) error {
	server, err := poc.StartSSHServer()
	if err != nil {
		return err
	}
	defer server.Close()

	fmt.Fprintln(os.Stderr, "WARNING: TAILCAT_ADDR is an ephemeral connection secret; share it only with the test client.")
	fmt.Printf("TAILCAT_ADDR=%s\n", server.Address())
	<-ctx.Done()
	return nil
}

func forward(ctx context.Context, address string) error {
	forwarder, err := poc.StartSSHForward(ctx, address)
	if err != nil {
		return err
	}
	defer forwarder.Close()

	fmt.Printf("LOCAL_ADDR=%s\n", forwarder.Address())
	pathCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	route, pathErr := forwarder.Route(pathCtx)
	cancel()
	if pathErr != nil {
		fmt.Fprintln(os.Stderr, "route probe unavailable:", pathErr)
	} else {
		fmt.Printf("ROUTE=%s\n", route)
	}

	<-ctx.Done()
	return nil
}
