package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/nickstrad/lab-tools/aiusage/internal/domain"
	"io"
	"text/tabwriter"
)

type Collector interface {
	Collect(context.Context) []domain.Row
}

func Run(ctx context.Context, args []string, out, errOut io.Writer, factory func() Collector) int {
	f := flag.NewFlagSet("aiusage", flag.ContinueOnError)
	f.SetOutput(errOut)
	asJSON := f.Bool("json", false, "print a JSON array; unknown numbers and reset times are null/empty")
	f.Usage = func() {
		fmt.Fprintln(errOut, "Usage: aiusage [--json]\nReport AI subscription windows and cloud billing, balances and gaps. No model calls.")
		f.PrintDefaults()
	}
	if e := f.Parse(args); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if f.NArg() != 0 {
		fmt.Fprintln(errOut, "aiusage: unexpected positional arguments")
		return 2
	}
	rows := factory().Collect(ctx)
	var err error
	if *asJSON {
		data := make([]domain.Data, 0, len(rows))
		for _, r := range rows {
			data = append(data, r.Data())
		}
		err = json.NewEncoder(out).Encode(data)
	} else {
		err = Table(out, rows)
	}
	if err != nil {
		fmt.Fprintln(errOut, "aiusage: could not write report")
		return 1
	}
	if ctx.Err() != nil {
		fmt.Fprintln(errOut, "aiusage: report canceled")
		return 1
	}
	return 0
}
func number(p *float64, unit string) string {
	if p == nil {
		return "—"
	}
	if unit == "percent" {
		return fmt.Sprintf("%.2f%%", *p)
	}
	if unit == "credits" {
		return fmt.Sprintf("%.0f credits", *p)
	}
	return fmt.Sprintf("$%.4f", *p)
}
func Table(out io.Writer, rows []domain.Row) error {
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	if _, e := fmt.Fprintln(w, "PROVIDER\tSCOPE / KEY\tUSED\tLIMIT\tREMAINING\tRESET\tSTATUS / REASON"); e != nil {
		return e
	}
	for _, row := range rows {
		d := row.Data()
		reset := d.ResetAt
		if reset == "" {
			reset = d.ResetCadence
		}
		if reset == "" {
			reset = "—"
		}
		status := d.Status
		if d.Reason != "" {
			status += " — " + d.Reason
		}
		if _, e := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", d.Provider, d.Scope, number(d.Used, d.Unit), number(d.Limit, d.Unit), number(d.Remaining, d.Unit), reset, status); e != nil {
			return e
		}
	}
	return w.Flush()
}
