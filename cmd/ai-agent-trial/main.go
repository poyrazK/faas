// Private zero-spend example for the simulated support tool trials.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/agenttrial"
)

func main() {
	if os.Getenv("GREGALE_AI_SIMULATED_TOOL_TRIALS") != "true" {
		fmt.Fprintln(os.Stderr, "Agent trials disabled")
		os.Exit(1)
	}
	s := agenttrial.Suite{Version: 1}
	flag.IntVar(&s.Order, "order", 1, "Synthetic order number")
	flag.IntVar(&s.Cents, "cents", 1200, "Synthetic refund amount in cents")
	save := flag.String("save", "", "Write this suite to a new JSON file")
	suite := flag.String("suite", "", "Read a saved synthetic suite instead of the order and cents defaults")
	contract := flag.String("contract", "", "Check a local reviewed MCP snapshot against the simulator")
	flag.Parse()
	if *suite != "" {
		if err := loadSuite(*suite, &s); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	if *contract != "" {
		if err := checkContract(*contract); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "Matched all three input schemas. Simulator contract", agenttrial.Contract())
	}
	if !s.Valid() || flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if *save != "" {
		file, err := os.OpenFile(*save, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err == nil {
			err = json.NewEncoder(file).Encode(s)
			if e := file.Close(); err == nil {
				err = e
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(agenttrial.Demo(s)); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
