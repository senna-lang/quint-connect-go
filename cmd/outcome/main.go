package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/senna-lang/quint-connect-go"
	"github.com/senna-lang/quint-connect-go/conformance"
)

func main() {
	fixture := flag.String("fixture", "", "ITF trace file")
	driver := flag.String("driver", "", "healthy, broken-init, or broken-second-add")
	extract := flag.String("extract", "act", "act or mbt")
	flag.Parse()
	if *fixture == "" || *driver == "" {
		fmt.Fprintln(os.Stderr, "usage: outcome -fixture FILE -driver NAME [-extract act|mbt]")
		os.Exit(2)
	}
	mode, err := conformance.ParseMode(*driver)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if *extract != "act" && *extract != "mbt" {
		fmt.Fprintln(os.Stderr, "extract must be act or mbt")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*fixture)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	err = quintconnect.Replay([][]byte{raw}, func() quintconnect.Driver {
		return conformance.New(mode, *extract == "mbt")
	}, conformance.Config(*extract == "mbt"))
	if err == nil {
		fmt.Println("pass")
		return
	}
	var mismatch *quintconnect.MismatchError
	if errors.As(err, &mismatch) {
		fmt.Printf("mismatch %d\n", mismatch.Step)
		return
	}
	fmt.Fprintln(os.Stderr, err)
	os.Exit(1)
}
