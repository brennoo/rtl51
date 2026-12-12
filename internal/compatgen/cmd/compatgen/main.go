package main

import (
	"fmt"
	"os"

	"github.com/brennoo/rtl51/internal/compatgen"
)

func main() {
	outPath := "docs/compatibility.md"
	if len(os.Args) > 1 {
		outPath = os.Args[1]
	}
	if err := os.WriteFile(outPath, []byte(compatgen.Render()), 0o644); err != nil {
		fmt.Fprintf(os.Stderr, "compatgen: write %s: %v\n", outPath, err)
		os.Exit(1)
	}
}
