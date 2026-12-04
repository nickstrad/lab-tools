package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
	"github.com/nickstrad/lab-tools/labexp/internal/store"
)

func writeOutput(w io.Writer, value any, jsonMode bool) error {
	encoder := json.NewEncoder(w)
	if jsonMode {
		return encoder.Encode(value)
	}
	table := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	switch rows := value.(type) {
	case string:
		_, err := fmt.Fprintln(w, rows)
		return err
	case []domain.Repo:
		fmt.Fprintln(table, "REPO\tREF\tPATH")
		for _, r := range rows {
			path := r.LocalPath
			if r.Artifact != "" {
				path = "artifact:" + r.Artifact
			}
			fmt.Fprintf(table, "%s\t%s\t%s\n", r.Slug, r.DefaultRef, path)
		}
	case []domain.Experiment:
		fmt.Fprintln(table, "EXPERIMENT\tKIND\tBACKEND\tENABLED\tSEED CURSOR")
		for _, r := range rows {
			fmt.Fprintf(table, "%s/%s\t%s\t%s\t%t\t%d\n", r.RepoSlug, r.Slug, r.Kind, r.Backend, r.Enabled, r.SeedCursor)
		}
	case []quarantineRow:
		fmt.Fprintln(table, "ITEM\tSTATE\tREASON\tFINGERPRINT\tCOUNT\tPROBATION DUE")
		for _, r := range rows {
			due := "-"
			if r.ProbationDueAt != nil {
				due = r.ProbationDueAt.Format(time.RFC3339)
			}
			fmt.Fprintf(table, "%s\t%s\t%s\t%s\t%d\t%s\n", r.Item, r.State, r.Reason, r.Fingerprint, r.Count, due)
		}
	case []domain.Campaign:
		fmt.Fprintln(table, "CAMPAIGN\tEXPERIMENT ID\tGOAL\tSTATUS")
		for _, r := range rows {
			fmt.Fprintf(table, "%s\t%d\t%s\t%s\n", r.Slug, r.ExperimentID, r.GoalType, r.Status)
		}
	case []domain.QueueItem:
		fmt.Fprintln(table, "ID\tEXPERIMENT ID\tPRIORITY\tSTATUS")
		for _, r := range rows {
			fmt.Fprintf(table, "%d\t%d\t%d\t%s\n", r.ID, r.ExperimentID, r.Priority, r.Status)
		}
	case []domain.Run:
		fmt.Fprintln(table, "ID\tEXPERIMENT ID\tBACKEND\tSTATUS\tSTARTED")
		for _, r := range rows {
			fmt.Fprintf(table, "%d\t%d\t%s\t%s\t%s\n", r.ID, r.ExperimentID, r.Backend, r.Status, r.StartedAt.Format(time.RFC3339))
		}
	case []store.FingerprintSummary:
		fmt.Fprintln(table, "EXPERIMENT\tFINGERPRINT\tCLASS\tCOUNT\tFIRST RUN\tLAST RUN\tFIRST SEEN\tLAST SEEN\tCOMMITS\tNOTE")
		for _, r := range rows {
			note := r.NoteState
			if note == "" {
				note = "-"
			}
			fmt.Fprintf(table, "%s\t%s\t%s\t%d\t%d\t%d\t%s\t%s\t%d\t%s\n", r.Experiment, r.Fingerprint, r.Class, r.Count,
				r.FirstRunID, r.LastRunID, r.FirstSeen, r.LastSeen, r.DistinctCommits, note)
		}
	case *store.QueryResult:
		writeQueryRow(table, rows.Columns)
		for _, row := range rows.Rows {
			cells := make([]string, 0, len(row))
			for _, cell := range row {
				if cell == nil {
					cells = append(cells, "NULL")
				} else {
					cells = append(cells, fmt.Sprint(cell))
				}
			}
			writeQueryRow(table, cells)
		}
		if rows.Truncated {
			fmt.Fprintln(table, "(results truncated)")
		}
	default:
		encoder.SetIndent("", "  ")
		return encoder.Encode(value)
	}
	return table.Flush()
}

func writeQueryRow(w io.Writer, cells []string) {
	escape := strings.NewReplacer("\\", "\\\\", "\t", "\\t", "\r", "\\r", "\n", "\\n", "\v", "\\v", "\f", "\\f")
	for i, cell := range cells {
		if i > 0 {
			fmt.Fprint(w, "\t")
		}
		fmt.Fprint(w, escape.Replace(cell))
	}
	fmt.Fprintln(w)
}
