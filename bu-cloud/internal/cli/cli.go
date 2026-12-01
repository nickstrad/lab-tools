// Package cli translates command arguments into Cloud service calls.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/nickstrad/lab-tools/bu-cloud/internal/cloud"
	"github.com/nickstrad/lab-tools/bu-cloud/internal/domain"
	"io"
	"strings"
	"time"
)

type Factory func(key, base string) (*cloud.Service, error)

const usage = `Usage: bu-cloud run --task goal [--model bu-ultrafast|bu-fast] [--timeout 5m]
       bu-cloud browsers list
       bu-cloud browser start [--timeout-minutes 10]
       bu-cloud browser stop <id>
BROWSER_USE_API_KEY is required; BROWSER_USE_API_BASE overrides the full v4 base URL.
Successful data output is JSON. Browser start transfers stop responsibility to you.`

func Run(ctx context.Context, args []string, out, errOut io.Writer, getenv func(string) string, factory Factory) int {
	fail := func(e error) int { fmt.Fprintln(errOut, "bu-cloud:", e); return 1 }
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Fprintln(errOut, usage)
		if len(args) == 0 {
			return 2
		}
		return 0
	}
	command := args[0]
	args = args[1:]
	if command == "browser" || command == "browsers" {
		if len(args) == 0 {
			fmt.Fprintln(errOut, usage)
			return 2
		}
		command += " " + args[0]
		args = args[1:]
	}
	switch command {
	case "run", "browsers list", "browser start", "browser stop":
	default:
		fmt.Fprintln(errOut, usage)
		return 2
	}
	flags := flag.NewFlagSet("bu-cloud "+command, flag.ContinueOnError)
	flags.SetOutput(errOut)
	flags.Usage = func() { fmt.Fprintln(errOut, usage); flags.PrintDefaults() }
	task, model := "", "bu-ultrafast"
	timeout := 5 * time.Minute
	minutes := 10
	if command == "run" {
		flags.StringVar(&task, "task", "", "agent goal")
		flags.StringVar(&model, "model", model, "bu-ultrafast or bu-fast")
		flags.DurationVar(&timeout, "timeout", timeout, "local run deadline (1s–1h); cleanup follows")
		flags.Func("max-steps", "unsupported by API v4; use --timeout", func(string) error { return errors.New("API v4 has no maxSteps field; use --timeout") })
	}
	if command == "browser start" {
		flags.IntVar(&minutes, "timeout-minutes", minutes, "server-side browser lifetime (1–240 minutes)")
	}
	if e := flags.Parse(args); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	var t domain.Task
	var e error
	if command == "browser stop" {
		if flags.NArg() != 1 || !domain.ValidID(flags.Arg(0)) {
			return fail(errors.New("browser stop requires one UUID"))
		}
	} else if flags.NArg() != 0 {
		return fail(errors.New("unexpected positional arguments (put flags before arguments)"))
	}
	if command == "run" {
		t, e = domain.NewTask(task, model, timeout)
		if e != nil {
			return fail(e)
		}
	}
	if command == "browser start" && (minutes < 1 || minutes > 240) {
		return fail(errors.New("browser timeout must be 1–240 minutes"))
	}
	key := getenv("BROWSER_USE_API_KEY")
	if strings.TrimSpace(key) == "" {
		return fail(errors.New("BROWSER_USE_API_KEY is required"))
	}
	s, e := factory(key, getenv("BROWSER_USE_API_BASE"))
	if e != nil {
		return fail(e)
	}
	var data any
	var browserID string
	var runErr error
	switch command {
	case "run":
		r, err := s.Run(ctx, t)
		if err != nil && (r.Validate() != nil || !domain.Terminal(r.Status)) {
			return fail(err)
		}
		runErr = err
		data = r
	case "browsers list":
		data, e = s.List(ctx)
	case "browser start":
		var b domain.Browser
		b, e = s.Start(ctx, minutes)
		data = b
		browserID = b.ID
	case "browser stop":
		data, e = s.Stop(ctx, flags.Arg(0))
	}
	if e != nil {
		return fail(e)
	}
	if e = json.NewEncoder(out).Encode(data); e != nil {
		if command == "browser start" {
			if cleanupErr := s.CleanupBrowser(browserID); cleanupErr != nil {
				return fail(errors.Join(errors.New("could not write results"), cleanupErr))
			}
		}
		return fail(errors.New("could not write results"))
	}
	if runErr != nil {
		return fail(runErr)
	}
	if r, ok := data.(domain.Result); ok && r.Status != "completed" {
		return fail(errors.New("agent run ended with status " + r.Status))
	}
	return 0
}
