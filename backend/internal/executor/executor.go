// Package executor defines the boundary between run orchestration and where a run physically executes.
package executor

import (
	"context"

	"qbench/internal/contract"
)

// EventSink receives run progress. Implementations persist and fan out events; executors must not
// assume anything about storage or transport, so a remote executor can relay the same calls.
type EventSink interface {
	State(status contract.RunStatus, message string)
	Progress(p contract.Progress)
	Metrics(s contract.Sample)
	Warning(message string)
}

// RunExecutor runs one versioned RunSpec. It returns a report even on failure when partial results
// exist; err is non-nil if the run did not complete. Cancellation is signalled through ctx.
type RunExecutor interface {
	// Mode labels the execution environment in reports (e.g. "local-single-host").
	Mode() string
	Execute(ctx context.Context, spec contract.RunSpec, sink EventSink) (*contract.Report, error)
}

// DatasetResolver maps an immutable dataset reference to a verified local directory.
type DatasetResolver func(ref contract.DatasetRef) (string, error)
