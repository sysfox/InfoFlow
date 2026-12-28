package backup

import (
	"context"
	"crypto/rand"
	"log/slog"
	"math/big"
	"time"
)

// NextDelay computes interval + uniform random jitter in [0, jitter].
func NextDelay(interval, jitter time.Duration) time.Duration {
	if interval <= 0 {
		return 0
	}
	if jitter <= 0 {
		return interval
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(jitter)+1))
	if err != nil {
		return interval
	}
	return interval + time.Duration(n.Int64())
}

// StartScheduler runs periodic (and optionally jittered/irregular) backups until ctx is cancelled.
func (s *Service) StartScheduler(ctx context.Context) {
	if s == nil || !s.opts.Enabled || s.opts.Interval <= 0 {
		slog.Info("scheduled backups disabled")
		return
	}
	slog.Info("starting backup scheduler",
		"interval", s.opts.Interval.String(),
		"jitter", s.opts.Jitter.String(),
		"dir", s.opts.BackupDir,
	)

	for {
		delay := NextDelay(s.opts.Interval, s.opts.Jitter)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
			if _, err := s.CreateBackup(ctx, CreateOptions{Trigger: TriggerScheduled}); err != nil {
				slog.Error("scheduled backup failed", "err", err)
			}
		}
	}
}
