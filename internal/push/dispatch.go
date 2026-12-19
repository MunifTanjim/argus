package push

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// goneRetention is how long a record marked gone stays after its last
// register. A device that does not come back in this time is removed.
const goneRetention = 30 * 24 * time.Hour

// Dispatcher delivers notifications to registered device targets via the sender,
// marking targets that come back gone.
type Dispatcher struct {
	store  *Store
	sender Sender
	log    *slog.Logger
}

// NewDispatcher returns a dispatcher backed by store and sender. log may be nil.
func NewDispatcher(store *Store, sender Sender, log *slog.Logger) *Dispatcher {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Dispatcher{store: store, sender: sender, log: log}
}

// Send delivers n to every registered device. Best-effort: per-device failures
// are logged and skipped, gone targets marked, so one bad device never blocks the rest.
// A record marked gone longer than goneRetention ago is removed.
func (d *Dispatcher) Send(ctx context.Context, n Notification) {
	recs, err := d.store.List()
	if err != nil {
		d.log.Warn("push: list targets", "err", err)
		return
	}
	now := time.Now()
	cutoff := now.Add(-goneRetention)
	live := recs[:0]
	for _, rec := range recs {
		if rec.Gone {
			if rec.seenBefore(cutoff) {
				_ = d.store.RemoveGone(rec.DeviceID, rec.Endpoint, cutoff)
			}
			continue
		}
		live = append(live, rec)
	}
	d.log.Info("push: delivering", "devices", len(live))
	for _, rec := range live {
		if rec.Paused(now) {
			d.log.Info("push: skipping paused device")
			continue
		}
		sctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := d.sender.Send(sctx, rec.Target, n)
		cancel()
		switch {
		case err == nil:
		case errors.Is(err, ErrGone):
			d.log.Info("push: marked gone target")
			_ = d.store.MarkGone(rec.DeviceID, rec.Endpoint)
		default:
			d.log.Warn("push: send failed", "err", err)
		}
	}
}

// Notify makes *Dispatcher a Sink, delivering to every registered device.
func (d *Dispatcher) Notify(ctx context.Context, n Notification) { d.Send(ctx, n) }

// SendTo delivers n to a single device (e.g. the test endpoint), marking the
// target when it is gone. A target already marked gone fails with ErrGone
// without a send. It deliberately ignores the pause state so a paused device
// can still confirm delivery with a test notification.
func (d *Dispatcher) SendTo(ctx context.Context, deviceID string, n Notification) error {
	rec, ok, err := d.store.Get(deviceID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotRegistered
	}
	if rec.Gone {
		return errMarkedGone
	}
	err = d.sender.Send(ctx, rec.Target, n)
	if errors.Is(err, ErrGone) {
		_ = d.store.MarkGone(deviceID, rec.Endpoint)
	}
	return err
}
