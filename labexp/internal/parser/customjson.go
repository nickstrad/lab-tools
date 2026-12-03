package parser

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"strings"
	"syscall"

	"github.com/nickstrad/lab-tools/labexp/internal/domain"
)

// ErrSummaryTooLarge is returned when a custom-json summary file exceeds MaxSummaryBytes.
var ErrSummaryTooLarge = errors.New("custom-json summary exceeds size limit")

type customJSONSummary struct {
	Passed             *int64             `json:"passed"`
	Failed             *int64             `json:"failed"`
	Skipped            *int64             `json:"skipped"`
	SeedsPassed        int64              `json:"seeds_passed"`
	SeedsFailed        int64              `json:"seeds_failed"`
	SeedsSkipped       int64              `json:"seeds_skipped"`
	FailureFingerprint string             `json:"failure_fingerprint"`
	ReplayCmd          string             `json:"replay_cmd"`
	Metrics            map[string]float64 `json:"metrics"`
}

func parseCustomJSONFile(summaryPath string, stdout, stderr []byte, exitCode int) (domain.ParseResult, error) {
	if strings.TrimSpace(summaryPath) == "" {
		return domain.ParseResult{}, fmt.Errorf("%w: custom-json parser requires summaryPath", domain.ErrInvalid)
	}
	f, err := os.OpenFile(summaryPath, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return domain.ParseResult{}, fmt.Errorf("open custom-json summary %q: %w", summaryPath, err)
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return domain.ParseResult{}, fmt.Errorf("stat custom-json summary %q: %w", summaryPath, err)
	}
	if !info.Mode().IsRegular() {
		return domain.ParseResult{}, fmt.Errorf("%w: custom-json summary %q must be a regular file", domain.ErrInvalid, summaryPath)
	}

	data, err := io.ReadAll(io.LimitReader(f, MaxSummaryBytes+1))
	if err != nil {
		return domain.ParseResult{}, fmt.Errorf("read custom-json summary %q: %w", summaryPath, err)
	}
	if len(data) > MaxSummaryBytes {
		return domain.ParseResult{}, fmt.Errorf("%w: %w: %q exceeds %d bytes", domain.ErrInvalid, ErrSummaryTooLarge, summaryPath, MaxSummaryBytes)
	}
	return ParseCustomJSON(data, stdout, stderr, exitCode)
}

// ParseCustomJSON decodes and validates a bounded custom-json summary payload
// into a domain.ParseResult.
func ParseCustomJSON(data, stdout, stderr []byte, exitCode int) (domain.ParseResult, error) {
	if len(data) > MaxSummaryBytes {
		return domain.ParseResult{}, fmt.Errorf("%w: %w: %d bytes > max %d", domain.ErrInvalid, ErrSummaryTooLarge, len(data), MaxSummaryBytes)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return domain.ParseResult{}, fmt.Errorf("%w: custom-json summary is empty", domain.ErrInvalid)
	}
	if trimmed[0] != '{' {
		return domain.ParseResult{}, fmt.Errorf("%w: custom-json summary must be a JSON object", domain.ErrInvalid)
	}

	var dto customJSONSummary
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&dto); err != nil {
		return domain.ParseResult{}, fmt.Errorf("%w: custom-json decode: %v", domain.ErrInvalid, err)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return domain.ParseResult{}, fmt.Errorf("%w: custom-json summary must contain a single JSON object", domain.ErrInvalid)
	}

	var metrics map[string]float64
	if dto.Metrics != nil {
		metrics = make(map[string]float64, len(dto.Metrics))
		maps.Copy(metrics, dto.Metrics)
	}

	// Earlier runner summaries used seeds_* names. An explicit canonical
	// count, including zero, takes precedence.
	if dto.Passed != nil {
		dto.SeedsPassed = *dto.Passed
	}
	if dto.Failed != nil {
		dto.SeedsFailed = *dto.Failed
	}
	if dto.Skipped != nil {
		dto.SeedsSkipped = *dto.Skipped
	}
	res := domain.ParseResult{
		SeedsPassed:        dto.SeedsPassed,
		SeedsFailed:        dto.SeedsFailed,
		SeedsSkipped:       dto.SeedsSkipped,
		FailureFingerprint: dto.FailureFingerprint,
		ReplayCmd:          dto.ReplayCmd,
		Metrics:            metrics,
	}

	if err := res.Validate(); err != nil {
		return domain.ParseResult{}, fmt.Errorf("custom-json validate: %w", err)
	}

	if res.SeedsFailed > 0 || exitCode != 0 {
		if res.ReplayCmd == "" {
			res.ReplayCmd = findReplayInStreams(stderr, stdout)
		}
		if res.FailureFingerprint == "" {
			tail := tailNonEmptyLines(stderr, MaxTailLines)
			if len(tail) == 0 {
				tail = tailNonEmptyLines(stdout, MaxTailLines)
			}
			fp := Fingerprint(domain.ParserCustomJSON, tail...)
			if fp == "" {
				fp = Fingerprint(domain.ParserCustomJSON, fmt.Sprintf("exit_code=%d", exitCode))
			}
			res.FailureFingerprint = fp
		}
	}

	domain.Assert(res.Validate() == nil, "ParseCustomJSON produced invalid ParseResult")
	return res, nil
}
