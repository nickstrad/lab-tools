package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/nickstrad/lab-tools/sstate/internal/coord"
	"github.com/nickstrad/lab-tools/sstate/internal/domain"
)

// JSON output shapes. Times are UTC RFC 3339 with nanoseconds; nullable
// fields are null rather than omitted; lists are [] when empty.

type planJSON struct {
	ID          int64  `json:"id"`
	Slug        string `json:"slug"`
	Title       string `json:"title"`
	Description string `json:"description"`
	CreatedAt   string `json:"created_at"`
}

type leaseJSON struct {
	ID            int64   `json:"id"`
	Chunk         string  `json:"chunk"`
	Holder        string  `json:"holder"`
	Scope         string  `json:"scope"`
	AcquiredAt    string  `json:"acquired_at"`
	HeartbeatAt   string  `json:"heartbeat_at"`
	ExpiresAt     string  `json:"expires_at"`
	ReleasedAt    *string `json:"released_at"`
	ReleaseReason *string `json:"release_reason"`
	Live          bool    `json:"live"`
}

type chunkJSON struct {
	ID        int64      `json:"id"`
	Plan      string     `json:"plan"`
	Slug      string     `json:"slug"`
	Title     string     `json:"title"`
	Detail    string     `json:"detail"`
	OwnerSide *string    `json:"owner_side"`
	Status    string     `json:"status"`
	BlockedOn string     `json:"blocked_on"`
	DependsOn []string   `json:"depends_on"`
	CreatedAt string     `json:"created_at"`
	UpdatedAt string     `json:"updated_at"`
	Lease     *leaseJSON `json:"lease"`
}

type eventJSON struct {
	ID      int64           `json:"id"`
	TS      string          `json:"ts"`
	Actor   string          `json:"actor"`
	Plan    string          `json:"plan"`
	Chunk   *string         `json:"chunk"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

type boardJSON struct {
	Plan        planJSON    `json:"plan"`
	GeneratedAt string      `json:"generated_at"`
	Chunks      []chunkJSON `json:"chunks"`
}

type claimJSON struct {
	Outcome  string     `json:"outcome"`
	Lease    leaseJSON  `json:"lease"`
	Previous *leaseJSON `json:"previous"`
	Chunk    chunkJSON  `json:"chunk"`
}

type chunkShowJSON struct {
	chunkJSON
	Leases []leaseJSON `json:"leases"`
	Events []eventJSON `json:"events"`
}

type importJSON struct {
	Plan     planJSON `json:"plan"`
	Chunks   int      `json:"chunks"`
	Leases   int      `json:"leases"`
	Notes    int      `json:"notes"`
	Warnings []string `json:"warnings"`
}

type initJSON struct {
	Dir           string `json:"dir"`
	DB            string `json:"db"`
	SchemaVersion int    `json:"schema_version"`
}

type exportJSON struct {
	Plan  string `json:"plan"`
	Out   string `json:"out"`
	Bytes int    `json:"bytes"`
}

func ts(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

func toPlan(p domain.Plan) planJSON {
	return planJSON{p.ID, p.Slug.String(), p.Title, p.Description, ts(p.CreatedAt)}
}

func toLease(l domain.Lease, chunk domain.Slug, now time.Time) leaseJSON {
	j := leaseJSON{ID: l.ID, Chunk: chunk.String(), Holder: l.Holder.String(), Scope: l.Scope, AcquiredAt: ts(l.AcquiredAt),
		HeartbeatAt: ts(l.HeartbeatAt), ExpiresAt: ts(l.ExpiresAt), Live: l.Live(now)}
	if l.ReleasedAt != nil {
		r, reason := ts(*l.ReleasedAt), l.ReleaseReason
		j.ReleasedAt, j.ReleaseReason = &r, &reason
	}
	return j
}

func toChunk(v coord.ChunkView, now time.Time) chunkJSON {
	c := v.Chunk
	j := chunkJSON{ID: c.ID, Plan: v.Plan.String(), Slug: c.Slug.String(), Title: c.Title, Detail: c.Detail, OwnerSide: c.OwnerSide,
		Status: string(c.Status), BlockedOn: c.BlockedOn, DependsOn: []string{}, CreatedAt: ts(c.CreatedAt), UpdatedAt: ts(c.UpdatedAt)}
	for _, d := range v.DependsOn {
		j.DependsOn = append(j.DependsOn, d.String())
	}
	if v.Lease != nil {
		l := toLease(*v.Lease, c.Slug, now)
		j.Lease = &l
	}
	return j
}

func toEvent(v coord.EventView) eventJSON {
	j := eventJSON{ID: v.Event.ID, TS: ts(v.Event.TS), Actor: v.Event.Actor.String(), Plan: v.Plan.String(), Type: string(v.Event.Type), Payload: v.Event.Payload}
	if v.Chunk != nil {
		s := v.Chunk.String()
		j.Chunk = &s
	}
	return j
}

func toEvents(evs []coord.EventView) []eventJSON {
	out := make([]eventJSON, 0, len(evs))
	for _, e := range evs {
		out = append(out, toEvent(e))
	}
	return out
}

func toBoard(b coord.Board) boardJSON {
	j := boardJSON{Plan: toPlan(b.Plan), GeneratedAt: ts(b.GeneratedAt), Chunks: make([]chunkJSON, 0, len(b.Chunks))}
	for _, v := range b.Chunks {
		j.Chunks = append(j.Chunks, toChunk(v, b.GeneratedAt))
	}
	return j
}

// localTime renders a time for humans in the local zone.
func localTime(t time.Time) string { return t.Local().Format("2006-01-02 15:04:05 MST") }

func roundDur(d time.Duration) time.Duration {
	if d < 0 {
		d = -d
	}
	if d >= time.Minute {
		return d.Round(time.Minute)
	}
	return d.Round(time.Second)
}

// leaseSummary is a one-cell description of a chunk's lease.
func leaseSummary(l *domain.Lease, now time.Time) (holder, expiry string) {
	if l == nil {
		return "-", "-"
	}
	if l.Live(now) {
		return l.Holder.String(), fmt.Sprintf("%s (in %s)", localTime(l.ExpiresAt), roundDur(l.ExpiresAt.Sub(now)))
	}
	return l.Holder.String() + " (expired)", fmt.Sprintf("%s (%s ago)", localTime(l.ExpiresAt), roundDur(now.Sub(l.ExpiresAt)))
}

func openDeps(v coord.ChunkView, status map[string]domain.Status) string {
	var open []string
	for _, d := range v.DependsOn {
		if status[d.String()] != domain.StatusDone {
			open = append(open, d.String())
		}
	}
	if len(v.DependsOn) == 0 {
		return "-"
	}
	if len(open) == 0 {
		return "done"
	}
	return strings.Join(open, ",")
}

// statusReasonWidth bounds the blocked reason shown in the human status
// table; chunk show, --json and export carry the full text.
const statusReasonWidth = 40

// clip shortens s to at most n runes, marking a cut with an ellipsis.
func clip(s string, n int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n-1]) + "…"
}

func cell(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "-"
	}
	return s
}

func writeBoard(w io.Writer, b coord.Board) error {
	status := map[string]domain.Status{}
	counts := map[domain.Status]int{}
	for _, v := range b.Chunks {
		status[v.Chunk.Slug.String()] = v.Chunk.Status
		counts[v.Chunk.Status]++
	}
	var bw bytes.Buffer
	fmt.Fprintf(&bw, "Plan %s — %s (as of %s)\n", b.Plan.Slug, b.Plan.Title, localTime(b.GeneratedAt))
	var parts []string
	for _, s := range domain.Statuses {
		if counts[s] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", s, counts[s]))
		}
	}
	if len(parts) == 0 {
		parts = []string{"no chunks"}
	}
	fmt.Fprintf(&bw, "%s\n\n", strings.Join(parts, ", "))
	tw := tabwriter.NewWriter(&bw, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "CHUNK\tSTATUS\tSIDE\tHOLDER\tLEASE EXPIRES\tOPEN DEPS\tTITLE")
	for _, v := range b.Chunks {
		side := "-"
		if v.Chunk.OwnerSide != nil {
			side = *v.Chunk.OwnerSide
		}
		holder, exp := leaseSummary(v.Lease, b.GeneratedAt)
		st := string(v.Chunk.Status)
		if v.Chunk.Status == domain.StatusBlocked {
			st += ": " + clip(v.Chunk.BlockedOn, statusReasonWidth)
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", v.Chunk.Slug, cell(st), cell(side), holder, exp, openDeps(v, status), cell(v.Chunk.Title))
	}
	tw.Flush()
	_, err := w.Write(bw.Bytes())
	return err
}

func mdCell(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	s = strings.ReplaceAll(s, "|", `\|`)
	if s == "" {
		return "-"
	}
	return s
}

// renderMarkdown renders the BOARD.md export artifact. Times are UTC so the
// file reads the same for everyone.
func renderMarkdown(b coord.Board, recent []coord.EventView) []byte {
	var w bytes.Buffer
	now := b.GeneratedAt
	status := map[string]domain.Status{}
	for _, v := range b.Chunks {
		status[v.Chunk.Slug.String()] = v.Chunk.Status
	}
	fmt.Fprintf(&w, "# %s — chunk board\n\n", b.Plan.Slug)
	fmt.Fprintf(&w, "Generated by `sstate export` at %s from the sstate database. Do not edit;\n", ts(now))
	fmt.Fprintf(&w, "change state with `sstate` commands and export again. Times are UTC.\n\n")
	if b.Plan.Title != b.Plan.Slug.String() {
		fmt.Fprintf(&w, "**%s**\n\n", mdCell(b.Plan.Title))
	}
	fmt.Fprintln(&w, "| chunk | title | side | status | holder | lease expires | open deps | blocked on |")
	fmt.Fprintln(&w, "| --- | --- | --- | --- | --- | --- | --- | --- |")
	for _, v := range b.Chunks {
		side := "-"
		if v.Chunk.OwnerSide != nil {
			side = *v.Chunk.OwnerSide
		}
		holder, exp := "-", "-"
		if v.Lease != nil {
			holder, exp = v.Lease.Holder.String(), ts(v.Lease.ExpiresAt)
			if !v.Lease.Live(now) {
				holder += " (expired)"
			}
		}
		fmt.Fprintf(&w, "| %s | %s | %s | %s | %s | %s | %s | %s |\n", mdCell(v.Chunk.Slug.String()), mdCell(v.Chunk.Title), mdCell(side),
			v.Chunk.Status, mdCell(holder), exp, mdCell(openDeps(v, status)), mdCell(v.Chunk.BlockedOn))
	}
	if len(recent) > 0 {
		fmt.Fprintf(&w, "\n## Recent events\n\n")
		for i := len(recent) - 1; i >= 0; i-- {
			e := recent[i]
			chunk := ""
			if e.Chunk != nil {
				chunk = " " + e.Chunk.String()
			}
			fmt.Fprintf(&w, "- %s %s %s%s %s\n", ts(e.Event.TS), e.Event.Actor, e.Event.Type, chunk, mdCell(payloadSummary(e.Event)))
		}
	}
	return w.Bytes()
}

// payloadSummary renders a compact one-line payload for humans.
func payloadSummary(e domain.Event) string {
	var m map[string]any
	if json.Unmarshal(e.Payload, &m) != nil {
		return ""
	}
	if t, ok := m["text"].(string); ok && e.Type == domain.EventNote {
		line := strings.Join(strings.Fields(t), " ")
		if len(line) > 160 {
			line = line[:157] + "..."
		}
		return line
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		if k == "legacy" || k == "text" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		b, _ := json.Marshal(m[k])
		v := string(b)
		if s, ok := m[k].(string); ok {
			v = s
		}
		parts = append(parts, k+"="+v)
	}
	s := strings.Join(parts, " ")
	if len(s) > 200 {
		s = s[:197] + "..."
	}
	return s
}

func writeEvents(w io.Writer, evs []coord.EventView) error {
	var b bytes.Buffer
	for _, e := range evs {
		chunk := "-"
		if e.Chunk != nil {
			chunk = e.Chunk.String()
		}
		fmt.Fprintf(&b, "#%d %s %s %s/%s %s %s\n", e.Event.ID, localTime(e.Event.TS), e.Event.Actor, e.Plan, chunk, e.Event.Type, payloadSummary(e.Event))
	}
	_, err := w.Write(b.Bytes())
	return err
}

// queryJSON encodes rows as an array of objects with keys in column order.
func queryJSON(cols []string, rows [][]any) ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('[')
	for i, row := range rows {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteByte('{')
		for j, c := range cols {
			if j > 0 {
				b.WriteByte(',')
			}
			k, err := json.Marshal(c)
			if err != nil {
				return nil, err
			}
			v, err := json.Marshal(row[j])
			if err != nil {
				return nil, err
			}
			b.Write(k)
			b.WriteByte(':')
			b.Write(v)
		}
		b.WriteByte('}')
	}
	b.WriteString("]\n")
	return b.Bytes(), nil
}

func queryTable(w io.Writer, cols []string, rows [][]any) error {
	var b bytes.Buffer
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(cols, "\t"))
	for _, row := range rows {
		cells := make([]string, len(row))
		for i, v := range row {
			if v == nil {
				cells[i] = "NULL"
			} else {
				cells[i] = strings.ReplaceAll(strings.Join(strings.Fields(fmt.Sprint(v)), " "), "\t", " ")
			}
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	tw.Flush()
	fmt.Fprintf(&b, "(%d rows)\n", len(rows))
	_, err := w.Write(b.Bytes())
	return err
}
