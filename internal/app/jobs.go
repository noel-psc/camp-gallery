package app

import (
	"context"
	"fmt"

	"sweet-camp/internal/jobs"
)

func (a *App) startJobs() error {
	return a.worker.Start(a.db, a.logger, a.executeJob, func(ctx context.Context) {
		a.cleanExports(ctx)
		a.cleanChunks(ctx)
	})
}
func (a *App) executeJob(ctx context.Context, j jobs.Job) error {
	switch j.Kind {
	case "preview":
		return a.processPreview(ctx, j)
	case "export":
		return a.processExport(ctx, j)
	}
	return fmt.Errorf("unknown task %q", j.Kind)
}
