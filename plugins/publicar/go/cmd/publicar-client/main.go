package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) == 3 && os.Args[1] == "hook" && os.Args[2] == "skill-chain-guard" {
		runSkillChainGuard()
		return
	}
	fmt.Fprintln(os.Stderr, "usage: publicar-client hook skill-chain-guard")
	os.Exit(2)
}
