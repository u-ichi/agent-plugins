package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/u-ichi/orca-projects/internal/mcpserver"
	"github.com/u-ichi/orca-projects/internal/orcacli"
	"github.com/u-ichi/orca-projects/internal/service"
	"github.com/u-ichi/orca-projects/internal/store"
)

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Println(mcpserver.ServerVersion)
			return
		}
	}
	var (
		interval  time.Duration
		threshold time.Duration
		once      bool
		asJSON    bool
	)
	flag.DurationVar(&interval, "interval", 5*time.Second, "polling interval for thread states and due wakeups")
	flag.DurationVar(&threshold, "long-turn-threshold", 600*time.Second, "duration above which a working turn is marked as a long turn")
	flag.BoolVar(&once, "once", false, "run a single tick and exit")
	flag.BoolVar(&asJSON, "json", false, "emit JSON tick reports")
	flag.Parse()

	st, err := store.Open("")
	if err != nil {
		fmt.Fprintln(os.Stderr, "orca-projectsd:", err)
		os.Exit(1)
	}
	svc := service.New(st, orcacli.NewClient(""))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	runTick := func() error {
		rep, tickErr := svc.RunDaemonTick(ctx, service.TickOptions{LongTurnThreshold: threshold})
		if tickErr != nil {
			fmt.Fprintln(os.Stderr, "orca-projectsd tick error:", tickErr)
			return tickErr
		}
		if asJSON && (once || len(rep.Events) > 0 || rep.FiredWakeups > 0) {
			b, _ := json.Marshal(rep)
			fmt.Println(string(b))
		} else if len(rep.Events) > 0 || rep.FiredWakeups > 0 {
			fmt.Printf("orca-projectsd: checked=%d fired_wakeups=%d events=%d\n", rep.CheckedThreads, rep.FiredWakeups, len(rep.Events))
		}
		return nil
	}

	if once {
		if err := runTick(); err != nil {
			os.Exit(1)
		}
		return
	}

	if interval < 500*time.Millisecond {
		interval = 500 * time.Millisecond
	}
	_ = runTick()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = runTick()
		}
	}
}
