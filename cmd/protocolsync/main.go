package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	write := flag.Bool("write", false, "write the generated Web protocol schema")
	check := flag.Bool("check", false, "verify protocol provenance and generated schema without writing")
	flag.Parse()
	if *write == *check {
		fmt.Fprintln(os.Stderr, "protocolsync: exactly one of -write or -check is required")
		os.Exit(2)
	}
	if err := run(*write); err != nil {
		fmt.Fprintf(os.Stderr, "protocolsync: %v\n", err)
		os.Exit(1)
	}
}
