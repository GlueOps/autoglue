package bg

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/glueops/autoglue/internal/models"
)

func TestTailBufferKeepsOnlyTheEnd(t *testing.T) {
	tb := &tailBuffer{max: 10}

	for i := 0; i < 100; i++ {
		if _, err := tb.Write([]byte("0123456789")); err != nil {
			t.Fatalf("write: %v", err)
		}
	}

	got := tb.String()
	if len(got) != 10 {
		t.Fatalf("tail length = %d, want 10", len(got))
	}
	if got != "0123456789" {
		t.Errorf("tail = %q, want the most recent bytes", got)
	}
}

func TestTailBufferUnboundedWhenMaxIsZero(t *testing.T) {
	tb := &tailBuffer{}
	for i := 0; i < 5; i++ {
		_, _ = tb.Write([]byte("ab"))
	}
	if got := tb.String(); got != "ababababab" {
		t.Errorf("tail = %q, want everything retained", got)
	}
}

func TestTailBufferConcurrentWritesDoNotRace(t *testing.T) {
	// stdout and stderr are pumped by separate goroutines into the same writer,
	// so this is the real access pattern. Run with -race to mean anything.
	tb := &tailBuffer{max: 1 << 16}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				_, _ = tb.Write([]byte(fmt.Sprintf("line-%d-%d\n", n, j)))
			}
		}(i)
	}
	wg.Wait()

	if got := strings.Count(tb.String(), "\n"); got != 800 {
		t.Errorf("line count = %d, want 800", got)
	}
}

// A status line must come after the output that led to it, although output is
// buffered and status lines are not.
func TestLogSinkKeepsOutputBeforeStatusLines(t *testing.T) {
	f := newBastionFixture(t)
	sink := NewLogSink(f.db, time.Now().UnixNano(), f.server.OrganizationID, models.JobLogSubjectServer, f.server.ID)
	_, _ = sink.Write([]byte("output\n"))
	sink.System("done")
	_, _ = sink.Write([]byte("more\n"))
	_ = sink.Close()

	var chunks []string
	if err := f.db.Model(&models.JobLog{}).Where("subject_id = ?", f.server.ID).Order("id").Pluck("chunk", &chunks).Error; err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(chunks, ""); got != "output\ndone\nmore\n" {
		t.Errorf("transcript = %q", got)
	}
}
