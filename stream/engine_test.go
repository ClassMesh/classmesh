package stream

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	domain "github.com/ClassMesh/classmesh"
	stage "github.com/ClassMesh/classmesh/internal/testkit"
	"github.com/ClassMesh/classmesh/stream/sink"
	"github.com/ClassMesh/classmesh/stream/source"
)

func records(payloads ...string) []domain.Record {
	rs := make([]domain.Record, len(payloads))
	for i, p := range payloads {
		rs[i] = domain.Record{ID: p, Data: []byte(p)}
	}
	return rs
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

type testOptions struct {
	Source        source.Source
	Stages        []domain.Stage
	Sink          sink.Sink
	Review        sink.Sink
	Logger        *slog.Logger
	MinConfidence float64
	Workers       int
}

func newTestEngine(options testOptions) (*Engine, error) {
	mesh, err := domain.NewWithOptions(domain.Options{
		Stages:        options.Stages,
		MinConfidence: options.MinConfidence,
		Logger:        options.Logger,
	})
	if err != nil {
		return nil, err
	}
	return New(Options{
		Source:  options.Source,
		Cascade: mesh,
		Sink:    options.Sink,
		Review:  options.Review,
		Logger:  options.Logger,
		Workers: options.Workers,
	})
}

func TestNewValidatesOptions(t *testing.T) {
	src := source.NewInMemory(nil)
	st := stage.NewStatic("s", nil)
	snk := sink.NewInMemory()
	mesh, err := domain.New(st)
	if err != nil {
		t.Fatalf("classmesh.New() error = %v", err)
	}
	e, err := New(Options{Source: src, Cascade: mesh, Sink: snk})
	if err != nil || e.logger != slog.Default() {
		t.Fatalf("New() = %v, %v, want the default logger", e, err)
	}

	cases := []struct {
		name    string
		options Options
		wantErr string
	}{
		{"missing source", Options{Cascade: mesh, Sink: snk}, "source"},
		{"missing cascade", Options{Source: src, Sink: snk}, "cascade"},
		{"missing sink", Options{Source: src, Cascade: mesh}, "sink"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := New(tc.options)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("New() error = %v, want mention of %q", err, tc.wantErr)
			}
		})
	}
}

func TestRunCascadesAndRoutesReview(t *testing.T) {
	src := source.NewInMemory(records("healthz", "payment failed", "garbage"))
	stage1 := stage.NewStatic("rules", map[string]string{"healthz": "noise"})
	stage2 := stage.NewStatic("model", map[string]string{"payment failed": "billing"})
	classified := sink.NewInMemory()
	review := sink.NewInMemory()

	e, err := newTestEngine(testOptions{
		Source: src,
		Stages: []domain.Stage{stage1, stage2},
		Sink:   classified,
		Review: review,
		Logger: discardLogger(),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	stats, err := e.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}

	if stats.Processed != 3 || stats.Classified != 2 || stats.Reviewed != 1 {
		t.Fatalf("stats = %+v, want Processed=3 Classified=2 Reviewed=1", stats)
	}
	if stats.ByStage["rules"] != 1 || stats.ByStage["model"] != 1 {
		t.Fatalf("ByStage = %v, want rules=1 model=1", stats.ByStage)
	}

	got := classified.Entries()
	if len(got) != 2 {
		t.Fatalf("classified entries = %d, want 2", len(got))
	}
	if got[0].Classification.Category != "noise" || got[0].Classification.Stage != "rules" {
		t.Fatalf("entry 0 = %+v, want noise via rules", got[0].Classification)
	}
	if got[1].Classification.Category != "billing" || got[1].Classification.Stage != "model" {
		t.Fatalf("entry 1 = %+v, want billing via model", got[1].Classification)
	}

	rev := review.Entries()
	if len(rev) != 1 || rev[0].Record.ID != "garbage" {
		t.Fatalf("review entries = %+v, want only the garbage record", rev)
	}
}

func TestRunWithoutReviewSinkDropsUnclassified(t *testing.T) {
	src := source.NewInMemory(records("garbage"))
	e, err := newTestEngine(testOptions{
		Source: src,
		Stages: []domain.Stage{stage.NewStatic("rules", nil)},
		Sink:   sink.NewInMemory(),
		Logger: discardLogger(),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	stats, err := e.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if stats.Processed != 1 || stats.Classified != 0 || stats.Reviewed != 1 {
		t.Fatalf("stats = %+v, want Processed=1 Classified=0 Reviewed=1", stats)
	}
}

func TestRunWarnsOnceForManyDrops(t *testing.T) {
	for _, workers := range []int{0, 4} {
		var buf bytes.Buffer
		stats, err := runEngine(t, testOptions{
			Source:  source.NewInMemory(records("first", "second", "third")),
			Stages:  []domain.Stage{stage.NewStatic("rules", nil)},
			Sink:    sink.NewInMemory(),
			Logger:  slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})),
			Workers: workers,
		})
		if err != nil || stats.Reviewed != 3 {
			t.Fatalf("workers=%d: Run() = %+v, %v, want three drops", workers, stats, err)
		}
		lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
		if len(lines) != 3 {
			t.Fatalf("workers=%d: want three log lines, got %q", workers, buf.String())
		}
		for i, id := range []string{"first", "second", "third"} {
			level := "DEBUG"
			if i == 0 {
				level = "WARN"
			}
			if !strings.Contains(lines[i], "level="+level) || !strings.Contains(lines[i], "record="+id) || !strings.Contains(lines[i], "unclassified") {
				t.Fatalf("workers=%d: want %s for %s, got %q", workers, level, id, lines[i])
			}
		}
	}
}

func TestBatcherCancellationWithoutCredit(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tc := range []struct {
		name string
		size int
		item rawItem
		ok   bool
	}{
		{"full batch", batchSize - 1, rawItem{}, true},
		{"partial batch", 1, rawItem{err: source.ErrDrained}, true},
		{"closed feed", 0, rawItem{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			results := make(chan *batch, 1)
			b := batcher{ctx: ctx, results: results, cur: &batch{records: sequentialRecords(tc.size)}}
			if b.append(tc.item, tc.ok) || len(results) != 1 {
				t.Fatal("cancelled batcher should stop and emit a terminal batch")
			}
			if end := <-results; !end.terminal || end.seq != 0 || !errors.Is(end.srcErr, context.Canceled) {
				t.Fatalf("terminal batch = %+v, want cancellation before dispatch", end)
			}
		})
	}
}

type failingStage struct{ err error }

func (f failingStage) Name() string { return "failing" }
func (f failingStage) Classify(context.Context, domain.Record) (domain.Classification, error) {
	return domain.Classification{}, f.err
}

func TestRunPropagatesStageError(t *testing.T) {
	boom := errors.New("boom")
	src := source.NewInMemory(records("a"))
	e, err := newTestEngine(testOptions{
		Source: src,
		Stages: []domain.Stage{failingStage{err: boom}},
		Sink:   sink.NewInMemory(),
		Logger: discardLogger(),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	stats, err := e.Run(context.Background())
	if !errors.Is(err, boom) {
		t.Fatalf("Run() error = %v, want wrapped boom", err)
	}
	if !strings.Contains(err.Error(), "failing") {
		t.Fatalf("Run() error = %v, want stage name in message", err)
	}
	var se *domain.StageError
	if !errors.As(err, &se) || se.Stage != "failing" {
		t.Fatalf("Run() error = %v, want *domain.StageError with Stage=failing", err)
	}
	if stats.Processed != 1 {
		t.Fatalf("stats.Processed = %d, want 1", stats.Processed)
	}
}

func TestRunHonorsContextCancellation(t *testing.T) {
	src := source.NewInMemory(records("a"))
	e, err := newTestEngine(testOptions{
		Source: src,
		Stages: []domain.Stage{stage.NewStatic("rules", nil)},
		Sink:   sink.NewInMemory(),
		Logger: discardLogger(),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Run() error = %v, want context.Canceled", err)
	}
}

type scoredStage struct {
	name       string
	confidence float64
}

func (s scoredStage) Name() string { return s.name }
func (s scoredStage) Classify(context.Context, domain.Record) (domain.Classification, error) {
	return domain.Classification{Category: "cat-" + s.name, Confidence: s.confidence, Stage: s.name}, nil
}

func TestNewRejectsInvalidMinConfidence(t *testing.T) {
	for _, bad := range []float64{-0.1, 1.5} {
		_, err := newTestEngine(testOptions{
			Source:        source.NewInMemory(nil),
			Stages:        []domain.Stage{stage.NewStatic("s", nil)},
			Sink:          sink.NewInMemory(),
			MinConfidence: bad,
		})
		if err == nil || !strings.Contains(err.Error(), "min confidence") {
			t.Fatalf("New(MinConfidence=%v) error = %v, want min confidence error", bad, err)
		}
	}
}

func TestRunConfidenceGateEscalates(t *testing.T) {
	src := source.NewInMemory(records("a"))
	low := scoredStage{name: "low", confidence: 0.4}
	high := scoredStage{name: "high", confidence: 0.9}
	classified := sink.NewInMemory()

	e, err := newTestEngine(testOptions{
		Source:        src,
		Stages:        []domain.Stage{low, high},
		Sink:          classified,
		MinConfidence: 0.7,
		Logger:        discardLogger(),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	stats, err := e.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if stats.Classified != 1 || stats.ByStage["high"] != 1 || stats.ByStage["low"] != 0 {
		t.Fatalf("stats = %+v, want the high-confidence stage to decide", stats)
	}
	got := classified.Entries()
	if len(got) != 1 || got[0].Classification.Stage != "high" || got[0].Classification.Confidence != 0.9 {
		t.Fatalf("entry = %+v, want high stage classification", got)
	}
}

func TestRunConfidenceGateRoutesToReviewWhenNothingPasses(t *testing.T) {
	src := source.NewInMemory(records("a"))
	review := sink.NewInMemory()
	e, err := newTestEngine(testOptions{
		Source:        src,
		Stages:        []domain.Stage{scoredStage{name: "low", confidence: 0.3}},
		Sink:          sink.NewInMemory(),
		Review:        review,
		MinConfidence: 0.7,
		Logger:        discardLogger(),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	stats, err := e.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if stats.Reviewed != 1 || stats.Classified != 0 {
		t.Fatalf("stats = %+v, want the gated record in review", stats)
	}
	if len(review.Entries()) != 1 {
		t.Fatalf("review entries = %d, want 1", len(review.Entries()))
	}
}

func TestRunZeroGateIsDisabled(t *testing.T) {
	src := source.NewInMemory(records("a"))
	e, err := newTestEngine(testOptions{
		Source: src,
		Stages: []domain.Stage{scoredStage{name: "any", confidence: 0.01}},
		Sink:   sink.NewInMemory(),
		Logger: discardLogger(),
	})
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	stats, err := e.Run(context.Background())
	if err != nil {
		t.Fatalf("Run() error = %v", err)
	}
	if stats.Classified != 1 {
		t.Fatalf("stats = %+v, want low-confidence decision accepted with gate disabled", stats)
	}
}
