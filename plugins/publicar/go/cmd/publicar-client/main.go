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
	if len(os.Args) > 1 && os.Args[1] == "hook" {
		fmt.Fprintln(os.Stderr, "usage: publicar-client hook skill-chain-guard")
		os.Exit(2)
	}
	if len(os.Args) > 1 && os.Args[1] == "ci-upload" {
		os.Exit(runCIUpload(os.Args[2:]))
	}
	os.Exit(runDeployCommand(os.Args[1:]))
}
