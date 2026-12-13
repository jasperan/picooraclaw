// PicoOraClaw - Oracle AI Database layer.
//
// Episodic memory (Spec 02): every finished agent turn that used tools becomes
// a replayable episode (goal, tool trajectory, outcome, status, duration). The
// recorder listens to the upstream runtime event bus, so no agent-loop code
// has to know about it; persistence goes through an EpisodeSink (Oracle
// PICO_EPISODES in cmd/picooraclaw).

package agent

import (
	"context"
	"encoding/json"
	"sync"

	runtimeevents "github.com/jasperan/picooraclaw/pkg/events"
	"github.com/jasperan/picooraclaw/pkg/logger"
)

// Episode is the durable record of one agent turn.
type Episode struct {
	SessionID  string
	Goal       string
	Trajectory string // JSON: [{tool, ok, args, error}...]
	Outcome    string
	Status     string // success | failed | interrupted
	DurationMS int64
}

// EpisodeSink persists finished episodes.
type EpisodeSink interface {
	SaveEpisode(ep Episode) error
}

type episodeToolStep struct {
	Tool  string         `json:"tool"`
	OK    bool           `json:"ok"`
	Args  map[string]any `json:"args,omitempty"`
	Error string         `json:"error,omitempty"`
}

// EpisodeRecorder turns runtime turn/tool events into episodes.
type EpisodeRecorder struct {
	sink     EpisodeSink
	minTools int

	mu      sync.Mutex
	pending map[string][]map[string]any // turn ID -> tool args in call order
	sub     runtimeevents.Subscription
}

// NewEpisodeRecorder creates a recorder. A nil sink makes it a no-op.
func NewEpisodeRecorder(sink EpisodeSink) *EpisodeRecorder {
	return &EpisodeRecorder{sink: sink, minTools: 1, pending: map[string][]map[string]any{}}
}

// Subscribe attaches the recorder to an agent loop's runtime event channel.
func (r *EpisodeRecorder) Subscribe(ctx context.Context, ch runtimeevents.EventChannel) error {
	if r == nil || r.sink == nil || ch == nil {
		return nil
	}
	sub, err := ch.Source("agent").OfKind(
		runtimeevents.KindAgentToolExecStart,
		runtimeevents.KindAgentTurnEnd,
	).Subscribe(ctx, runtimeevents.SubscribeOptions{
		Name:         "oracle-episode-recorder",
		Buffer:       256,
		Backpressure: runtimeevents.DropNewest,
		Concurrency:  runtimeevents.Locked,
	}, func(_ context.Context, evt runtimeevents.Event) error {
		r.HandleEvent(evt)
		return nil
	})
	if err != nil {
		return err
	}
	r.sub = sub
	return nil
}

// Close detaches the recorder from the event bus.
func (r *EpisodeRecorder) Close() error {
	if r == nil || r.sub == nil {
		return nil
	}
	return r.sub.Close()
}

// HandleEvent consumes one runtime event. Exposed for tests.
func (r *EpisodeRecorder) HandleEvent(evt runtimeevents.Event) {
	if r == nil || r.sink == nil {
		return
	}
	// Sub-turns (spawned subagents) are part of their parent's episode.
	if evt.Correlation.ParentTurnID != "" {
		return
	}
	switch evt.Kind {
	case runtimeevents.KindAgentToolExecStart:
		p, ok := evt.Payload.(ToolExecStartPayload)
		if !ok {
			return
		}
		r.mu.Lock()
		r.pending[evt.Scope.TurnID] = append(r.pending[evt.Scope.TurnID], p.Arguments)
		r.mu.Unlock()
	case runtimeevents.KindAgentTurnEnd:
		p, ok := evt.Payload.(TurnEndPayload)
		if !ok {
			return
		}
		r.mu.Lock()
		args := r.pending[evt.Scope.TurnID]
		delete(r.pending, evt.Scope.TurnID)
		r.mu.Unlock()
		r.finalize(evt.Scope.SessionKey, p, args)
	}
}

func (r *EpisodeRecorder) finalize(sessionKey string, p TurnEndPayload, args []map[string]any) {
	if p.UserMessage == "" || len(p.ToolExecutions) < r.minTools {
		return // no goal or no tool activity worth replaying
	}
	steps := make([]episodeToolStep, 0, len(p.ToolExecutions))
	failed := p.Status == TurnEndStatusError
	for i, te := range p.ToolExecutions {
		step := episodeToolStep{Tool: te.Name, OK: te.Success, Error: te.ErrorSummary}
		if i < len(args) {
			step.Args = args[i]
		}
		if !te.Success {
			failed = true
		}
		steps = append(steps, step)
	}
	status := "success"
	switch {
	case p.Status == TurnEndStatusAborted:
		status = "interrupted"
	case failed:
		status = "failed"
	}
	trajectory, _ := json.Marshal(steps)
	ep := Episode{
		SessionID:  sessionKey,
		Goal:       truncateRunes(p.UserMessage, 4000),
		Trajectory: string(trajectory),
		Outcome:    truncateRunes(p.FinalContent, 4000),
		Status:     status,
		DurationMS: max(p.Duration.Milliseconds(), 0),
	}
	if err := r.sink.SaveEpisode(ep); err != nil {
		logger.WarnCF("oracle", "Failed to save episode", map[string]any{"session": sessionKey, "error": err.Error()})
	}
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
