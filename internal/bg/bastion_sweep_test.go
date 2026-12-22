package bg

import (
	"context"
	"testing"
	"time"

	"github.com/glueops/autoglue/internal/testutil/pgtest"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
)

// sweep runs one claim tick through a real River client. The client does not
// serve the clusters queue, so the bootstraps it dispatches stay queued.
func sweep(t *testing.T, f bastionFixture) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, pgtest.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	workers := river.NewWorkers()
	river.AddWorker(workers, &BastionSweepWorker{db: f.db})
	river.AddWorker(workers, &BastionBootstrapWorker{db: f.db}) // River refuses to insert unknown kinds
	client, err := river.NewClient(riverpgxv5.New(pool), &river.Config{
		Workers: workers,
		Queues:  map[string]river.QueueConfig{QueueMaintenance: {MaxWorkers: 1}},
	})
	if err != nil {
		t.Fatal(err)
	}
	events, unsubscribe := client.Subscribe(river.EventKindJobCompleted, river.EventKindJobFailed)
	defer unsubscribe()
	if err := client.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Stop(context.Background()) }()

	if _, err := client.Insert(ctx, BastionSweepArgs{}, nil); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-events:
		if e.Kind != river.EventKindJobCompleted {
			t.Fatalf("sweep failed: %v", e.Job.Errors)
		}
	case <-ctx.Done():
		t.Fatal("sweep did not finish")
	}
}

func (f bastionFixture) active(t *testing.T) bool {
	t.Helper()
	active, err := BootstrapActive(f.db, f.server.ID)
	if err != nil {
		t.Fatal(err)
	}
	return active
}

// A bastion is ready while its job is still enrolling it. Asking for another
// bootstrap in that window must not be lost, nor leave it in provisioning.
func TestSweepKeepsRequestMadeDuringBootstrap(t *testing.T) {
	f := newBastionFixture(t)
	setStatus := func(status string) {
		t.Helper()
		if err := setServerStatus(f.db, f.server.ID, status); err != nil {
			t.Fatal(err)
		}
	}
	setJob := func(set string) {
		t.Helper()
		if err := f.db.Exec(`UPDATE river_job SET `+set+` WHERE kind = 'bootstrap_bastion' AND args->>'server_id' = ?`, f.server.ID.String()).Error; err != nil {
			t.Fatal(err)
		}
	}

	if f.active(t) {
		t.Fatal("active before anything was queued")
	}
	setStatus("pending")
	sweep(t, f)
	if got := f.status(t); got != "provisioning" || !f.active(t) {
		t.Fatalf("after the first sweep: status = %q, active = %v", got, f.active(t))
	}

	setJob("state = 'running', attempted_at = now()")
	setStatus("pending")
	sweep(t, f)
	if got := f.status(t); got != "pending" {
		t.Fatalf("status = %q while the previous job runs, want pending", got)
	}

	setJob("state = 'completed', finalized_at = now()")
	if f.active(t) {
		t.Error("a completed job counts as active")
	}
	sweep(t, f)
	if got := f.status(t); got != "provisioning" || !f.active(t) {
		t.Fatalf("the request was not picked up: status = %q, active = %v", got, f.active(t))
	}

	// Its worker died: the row stays running, but no output will follow.
	if err := f.db.Exec(`UPDATE river_job SET state = 'running', attempted_at = ?
		WHERE kind = 'bootstrap_bastion' AND state = 'available' AND args->>'server_id' = ?`,
		time.Now().Add(-bootstrapTimeout-time.Minute), f.server.ID.String()).Error; err != nil {
		t.Fatal(err)
	}
	if f.active(t) {
		t.Error("a job running past its timeout counts as active")
	}
}
