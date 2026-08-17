package background

import (
	"context"
	"time"

	"github.com/hualong/patrol/internal/app"
	"github.com/hualong/patrol/internal/domain"
)

// Worker runs the platform's background maintenance: SLA escalation, missed-patrol
// detection and offline-cache backfill. Each scan is exposed as a synchronous
// method so tests stay deterministic, while the Run* loops drive them on a ticker.
type Worker struct {
	app *app.Service
}

// New creates a background worker bound to an application service.
func New(a *app.Service) *Worker { return &Worker{app: a} }

// RunSLAMonitor periodically escalates SLA-breached reports until ctx is done.
func (w *Worker) RunSLAMonitor(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.ScanSLA()
		}
	}
}

// ScanSLA escalates any submitted fire/wildlife report whose 30-minute window
// has elapsed. Returns the number of reports escalated this pass.
func (w *Worker) ScanSLA() int {
	escalated := 0
	for _, r := range w.app.Reports() {
		if r.IsClosed() || r.Status != domain.ReportStatusSubmitted {
			continue
		}
		if r.Type.SLARequired() && r.SLABreached {
			if err := w.app.EscalateReport(r.EventID); err == nil {
				escalated++
			}
		}
	}
	return escalated
}

// RunMissedPatrolChecker periodically marks off-route patrols as missed.
func (w *Worker) RunMissedPatrolChecker(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			w.ScanMissedPatrols()
		}
	}
}

// ScanMissedPatrols delegates to the application service, which marks
// in-progress tasks as missed once their deviation exceeds 50m and persists.
func (w *Worker) ScanMissedPatrols() int {
	return w.app.MarkMissedPatrols()
}

// BackfillAll flushes every terminal's offline cache. Returns the number of
// events successfully replayed across all terminals.
func (w *Worker) BackfillAll() int {
	total := 0
	for _, id := range w.app.KnownTerminals() {
		n, _ := w.app.Backfill(id)
		total += n
	}
	return total
}
